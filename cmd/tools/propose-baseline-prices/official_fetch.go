package main

import (
	"context"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type officialPage struct {
	File, Vendor, URL, Mode string
}

type officialResult struct {
	officialPage
	body []byte
	note officialSourceNote
}

type officialSourceNote struct {
	Vendor      string   `json:"vendor"`
	BillingMode string   `json:"billing_mode"`
	URL         string   `json:"requested_url"`
	ResolvedURL string   `json:"resolved_url,omitempty"`
	FetchedAt   string   `json:"fetched_at,omitempty"`
	SHA256      string   `json:"body_sha256,omitempty"`
	Quotes      []string `json:"subscription_terms,omitempty"`
	ParsedRows  int      `json:"parsed_rows"`
	Error       string   `json:"error,omitempty"`
}

func officialPages() []officialPage {
	pages := make([]officialPage, 0, len(vendorPage)+6)
	for file, page := range vendorPage {
		pages = append(pages, officialPage{file, page.Vendor, page.URL, "api"})
	}
	pages = append(pages,
		officialPage{"moonshot.md", "moonshot", "https://platform.moonshot.ai/docs/pricing/chat", "api"},
		officialPage{"aliyun.md", "aliyun", "https://help.aliyun.com/zh/model-studio/model-pricing", "api"},
		officialPage{"minimax-token-plan.md", "minimax", "https://platform.minimax.io/subscribe/token-plan", "token_plan"},
		officialPage{"aliyun-token-plan.md", "aliyun", "https://help.aliyun.com/zh/model-studio/token-plan-personal-overview", "token_plan"},
		officialPage{"aliyun-coding-plan.md", "aliyun", "https://help.aliyun.com/zh/model-studio/coding-plan", "code_plan"},
		officialPage{"zhipu-coding-plan.md", "zhipu", "https://docs.bigmodel.cn/cn/coding-plan/overview", "code_plan"},
	)
	slices.SortFunc(pages, func(a, b officialPage) int { return strings.Compare(a.File, b.File) })
	return pages
}

func officialHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 18 * time.Second,
		CheckRedirect: func(req *http.Request, previous []*http.Request) error {
			// Only redirects among the first-party domains needed by our fixed
			// source list. Never follow an arbitrary URL returned by a page.
			if len(previous) < 5 && req.URL.Scheme == "https" && samePricePublisher(previous[0].URL, req.URL) {
				return nil
			}
			return fmt.Errorf("redirect outside pricing publisher: %s", req.URL.Hostname())
		},
	}
}

func samePricePublisher(source, target *url.URL) bool {
	a, b := source.Hostname(), target.Hostname()
	if a == b {
		return true
	}
	for _, publisher := range [][]string{
		{"platform.openai.com", "developers.openai.com", "openai.com"},
		{"docs.anthropic.com", "platform.claude.com", "docs.claude.com", "www.anthropic.com"},
		{"ai.google.dev", "aistudio.google.com", "developers.google.com"},
		{"platform.minimax.io", "www.minimax.io"},
		{"docs.x.ai", "x.ai", "docs.grok.com"},
		{"www.volcengine.com", "docs.volcengine.com"},
		{"platform.moonshot.ai", "platform.kimi.ai"},
	} {
		if slices.Contains(publisher, a) && slices.Contains(publisher, b) {
			return true
		}
	}
	return false
}

func fetchOfficial(ctx context.Context, vendors string) []officialResult {
	pages := officialPages()
	if vendors != "" {
		wanted := strings.Split(strings.ToLower(vendors), ",")
		pages = slices.DeleteFunc(pages, func(page officialPage) bool {
			for _, name := range wanted {
				if strings.TrimSpace(name) == page.Vendor {
					return false
				}
			}
			return true
		})
	}
	client := officialHTTPClient()
	results := make([]officialResult, len(pages))
	var wg sync.WaitGroup
	for i, page := range pages {
		wg.Go(func() { results[i] = fetchOfficialPage(ctx, client, page) })
	}
	wg.Wait()
	return results
}

const officialSizeLimit = 8 << 20

func fetchOfficialPage(ctx context.Context, client *http.Client, page officialPage) officialResult {
	result := officialResult{officialPage: page, note: officialSourceNote{
		Vendor: page.Vendor, BillingMode: page.Mode, URL: page.URL,
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, page.URL, nil)
	if err != nil {
		result.note.Error = err.Error()
		return result
	}
	req.Header.Set("Accept", "text/markdown, text/html;q=0.8, text/plain;q=0.6")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; model-pricing-inventory)")
	res, err := client.Do(req)
	if err != nil {
		result.note.Error = err.Error()
		return result
	}
	defer res.Body.Close()
	result.note.ResolvedURL = res.Request.URL.String()
	if res.StatusCode != http.StatusOK {
		result.note.Error = res.Status
		return result
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, officialSizeLimit+1))
	if err != nil || len(raw) > officialSizeLimit {
		result.note.Error = "could not read complete response within size limit"
		return result
	}
	if len(raw) == 0 {
		result.note.Error = "empty response"
		return result
	}
	ctype := strings.ToLower(res.Header.Get("Content-Type"))
	body := string(raw)
	if strings.Contains(ctype, "html") {
		body = normalizePriceDocument(body, true)
		if page.Mode != "api" && !priceAmount.MatchString(body) {
			body = compactHTMLText(htmlTags.ReplaceAllString(nonPriceMarkup.ReplaceAllString(string(raw), ""), " "))
		}
	} else if embeddedPriceTable.MatchString(body) {
		body = normalizePriceDocument(body, false)
	}
	result.note.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	result.note.SHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	result.body = []byte(strings.ReplaceAll(body, `\$`, "$"))
	if page.Mode != "api" {
		result.note.Quotes = subscriptionTerms(string(result.body))
	}
	if !priceAmount.Match(result.body) {
		result.note.Error = "no explicit monetary prices in the response"
	}

	return result
}

var priceAmount = regexp.MustCompile(`(?i)([$¥￥€£]\s*[0-9]|[0-9][\d,.]*\s*(元|USD|CNY|US\$))`)
var planAllowance = regexp.MustCompile(`(?i)([0-9][\d,.]*\s*[kmb]?\s*(tokens?|credits?|requests?|次请求|积分)|每\s*(周|月|[0-9]+\s*小时))`)

func subscriptionTerms(body string) []string {
	var quotes []string
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || (!priceAmount.MatchString(line) && !planAllowance.MatchString(line)) {
			continue
		}
		runes := []rune(line)
		if len(runes) > 500 {
			line = string(runes[:500]) + "…"
		}
		quotes = append(quotes, line)
	}
	return quotes
}

var htmlTags = regexp.MustCompile(`<[^>]*>`)
var embeddedPriceTable = regexp.MustCompile(`(?is)<table(?:\s[^>]*)?>.*?</table\s*>`)
var nonPriceMarkup = regexp.MustCompile(`(?is)<(?:script|style|head|nav|footer|svg)\b[^>]*>.*?</(?:script|style|head|nav|footer|svg)\s*>`)

// Only simple rectangular HTML tables are promoted to Markdown. Preserve the
// lines of a merged table as evidence without declaring a misleading header.
func normalizePriceDocument(body string, fullHTML bool) string {
	if !fullHTML {
		return embeddedPriceTable.ReplaceAllStringFunc(body, func(table string) string {
			return "\n" + normalizePriceDocument(table, true) + "\n"
		})
	}
	decoder := xml.NewDecoder(strings.NewReader(nonPriceMarkup.ReplaceAllString(body, "")))
	decoder.Strict = false
	decoder.AutoClose = xml.HTMLAutoClose
	decoder.Entity = xml.HTMLEntity
	var content strings.Builder
	var table []string
	var row []string
	var cell strings.Builder
	inTable, inCell, header, merged := false, false, false, false
	for {
		token, err := decoder.RawToken()
		if err == io.EOF {
			return content.String()
		}
		if err != nil {
			// An incomplete response may lack the conditions that qualify a price.
			return ""
		}
		switch t := token.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			switch name {
			case "table":
				if !inTable {
					table, merged = nil, false
				}
				inTable = true
			case "tr":
				row, header = nil, true
			case "td", "th":
				cell.Reset()
				inCell = true
				header = header && name == "th"
				for _, attr := range t.Attr {
					if (attr.Name.Local == "rowspan" || attr.Name.Local == "colspan") && attr.Value != "1" {
						merged = true
					}
				}
			case "h1", "h2", "h3", "h4", "h5", "h6":
				if !inTable {
					fmt.Fprintf(&content, "\n\n%s ", strings.Repeat("#", int(name[1]-'0')))
				}
			case "p", "li", "section", "article", "br":
				if !inTable {
					content.WriteByte('\n')
				}
			}
		case xml.EndElement:
			switch strings.ToLower(t.Name.Local) {
			case "td", "th":
				row = append(row, strings.ReplaceAll(compactHTMLText(cell.String()), "|", "/"))
				inCell = false
			case "tr":
				if len(row) > 0 {
					table = append(table, "| "+strings.Join(row, " | ")+" |")
					if header {
						table = append(table, "|"+strings.Repeat(" --- |", len(row)))
					}
				}
			case "table":
				content.WriteByte('\n')
				for _, line := range table {
					if merged && strings.HasPrefix(line, "| --- |") {
						continue
					}
					content.WriteString(line + "\n")
				}
				content.WriteByte('\n')
				inTable = false
			case "div", "p", "li", "section", "article", "h1", "h2", "h3", "h4", "h5", "h6":
				if !inTable {
					content.WriteByte('\n')
				}
			}
		case xml.CharData:
			if inCell {
				cell.Write(t)
				cell.WriteByte(' ')
			} else if !inTable {
				text := compactHTMLText(string(t))
				if text != "" {
					content.WriteString(text + " ")
				}
			}
		}
	}
}

func compactHTMLText(text string) string {
	return strings.Join(strings.Fields(html.UnescapeString(text)), " ")
}
