// Command localctl —— 宿主侧的本地推理服务小工具（感知 / 启动 / 触发注册）。
//
// # 为什么要有这个 CLI（而不是只在网关里做）
//
// 网关经常跑在 Docker 里（容器内 127.0.0.1 指的是**容器自己**）⇒
//
//	  容器里既**看不见**宿主机上跑着的 ollama，也**起不了**宿主机的进程。
//
//		感知  → 网关侧扫描（localservice.Scanner 在网关的网络视角里探，
//		        容器内会自动加 host.docker.internal）⇒ 走网关的 admin 端点。
//		启动  → **必须在宿主侧做**（ollama 二进制在宿主机上）⇒ 走本 CLI。
//		注册  → 网关侧写库（凭据加密、占位凭据、发现触发都在网关里）⇒ 走 admin 端点。
//
// # 用法
//
//	localctl scan                     # 列出本机可达的本地推理服务
//	localctl start ollama             # 拉起 ollama（并等它就绪）
//	localctl register                 # 让网关扫描并注册（走 admin API）
//
// # 环境变量
//
//	LLM_GATEWAY_ADMIN_USER      登录网关管理面（默认 admin）
//	LLM_GATEWAY_ADMIN_PASSWORD  登录网关管理面
//	LLM_GATEWAY_URL             网关地址（默认 http://127.0.0.1:8782）
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/localservice"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "scan":
		runScan(os.Args[2:])
	case "start":
		runStart(os.Args[2:])
	case "register":
		runRegister(os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知子命令 %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `localctl —— 本地推理服务工具

用法：
  localctl scan [--json]              列出本机可达的本地推理服务
  localctl start <kind> [--port N]     拉起可机器化启动的运行时（当前只有 ollama）
  localctl register [--gateway URL]    让网关扫描并注册为供应商

环境变量：
  LLM_GATEWAY_URL             网关地址（默认 http://127.0.0.1:8782）
  LLM_GATEWAY_ADMIN_USER      管理面用户名（默认 admin）
  LLM_GATEWAY_ADMIN_PASSWORD  管理面密码
`)
}

// runScan 扫本机（宿主视角）并打印结果。
//
// ★ ★★ **档位用仓内静态真源（★ 2026-12-02 第 165 轮实测 ★）★★：
//
// ★ 扫描在**宿主侧**做（★ 那是本 CLI 的独立价值：★ 容器看不见本机的端口 ★）
// ⇒ ★ 而「同一 kind 的多档」必须按**档位**归并（★ whisper.cpp 的 8081／8082
//   是**两个供应商** ★）⇒ ★ 而档位**只能来自目录**（★ 本包不猜 ★）★★
//
// ★ 而本 CLI **既没有 DB 连接、★ 也没有管理面凭据** ⇒ ★ ⇒ **⇒ 它用的是**
// **★ `localservice.StaticRuntimeTiers()`（★ 仓内静态真源 ＋ 门守着它与迁移
// 逐条一致 ★）★★ ⇒ ⇒ ★ **⇒ 宿主侧零凭据、★ 也能按档位归并** ★★★
//
// ★ 而**实测**：★ 不带档位时 whisper.cpp 的 8081／8082 只报一个（★ 归并掉了
// 高精档 ★）⇒ ★ 带档位后**两档都在** ★★
func runScan(args []string) {
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	_ = fs.Parse(args)

	scanner := localservice.NewScanner(localservice.Options{
		Tiers: localservice.StaticRuntimeTiers(),
	})
	report := scanner.Scan(context.Background())

	if *asJSON {
		out := map[string]any{
			"services": report.Services,
			"attempts": report.Attempts,
		}
		blob, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "序列化失败：%v\n", err)
			os.Exit(1)
		}
		fmt.Println(string(blob))
		return
	}

	if len(report.Services) == 0 {
		fmt.Println("未发现本地推理服务。")
	} else {
		fmt.Printf("发现 %d 个本地推理服务：\n", len(report.Services))
		for _, svc := range report.Services {
			fmt.Printf("  · %-12s %s（%d 个模型）\n", svc.Kind, svc.RootURL, len(svc.Models))
			for _, m := range svc.Models {
				fmt.Printf("      - %s\n", m)
			}
		}
	}
	// 把「探过但没认出来」的端点也报出来（否则运维看不到「扫过了」）。
	var missed []string
	for _, a := range report.Attempts {
		if !a.Recognized {
			missed = append(missed, fmt.Sprintf("%s（%s）", a.Root, a.Reason))
		}
	}
	if len(missed) > 0 {
		fmt.Printf("\n另有 %d 个候选端点不是本地推理服务：\n", len(missed))
		for _, m := range missed {
			fmt.Printf("  · %s\n", m)
		}
	}
}

// runStart 拉起一个本地运行时（宿主侧执行）。
func runStart(args []string) {
	fs := flag.NewFlagSet("start", flag.ExitOnError)
	port := fs.Int("port", 0, "监听端口（0＝运行时默认端口）")
	host := fs.String("host", "127.0.0.1", "监听地址")
	_ = fs.Parse(args)

	kind := ""
	if fs.NArg() > 0 {
		kind = strings.TrimSpace(fs.Arg(0))
	}
	if kind == "" {
		fmt.Fprintln(os.Stderr, "用法：localctl start <kind> [--port N]")
		os.Exit(2)
	}
	rt, ok := localservice.RuntimeByKind(kind)
	if !ok {
		fmt.Fprintf(os.Stderr, "未知运行时 %q（已知：%s）\n", kind, knownKinds())
		os.Exit(2)
	}
	res, err := localservice.Start(context.Background(), rt, localservice.StartOptions{
		Host: *host,
		Port: *port,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动失败：%v\n", err)
		if res.Hint != "" {
			fmt.Fprintf(os.Stderr, "人工启动提示：%s\n", res.Hint)
		}
		os.Exit(1)
	}
	if res.AlreadyRunning {
		fmt.Printf("%s 已在运行（%s，版本 %s）\n", rt.DisplayName, res.RootURL, res.Version)
		return
	}
	fmt.Printf("%s 已就绪（pid=%d，%s，版本 %s）\n日志：%s\n",
		rt.DisplayName, res.PID, res.RootURL, res.Version, res.LogPath)
}

// runRegister 让网关扫描并注册（走 admin API，凭据加密与发现触发都在网关侧）。
func runRegister(args []string) {
	fs := flag.NewFlagSet("register", flag.ExitOnError)
	gateway := fs.String("gateway", envOr("LLM_GATEWAY_URL", "http://127.0.0.1:8782"), "网关地址")
	_ = fs.Parse(args)

	token, err := login(*gateway)
	if err != nil {
		fmt.Fprintf(os.Stderr, "登录网关失败：%v\n", err)
		os.Exit(1)
	}
	body, status, err := callGateway(*gateway, token, http.MethodPost, "/api/admin/local-services/register", nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "注册调用失败：%v\n", err)
		os.Exit(1)
	}
	fmt.Printf("HTTP %d\n%s\n", status, body)
}

// login 用管理面账号换 token。
func login(gateway string) (string, error) {
	user := envOr("LLM_GATEWAY_ADMIN_USER", "admin")
	password := os.Getenv("LLM_GATEWAY_ADMIN_PASSWORD")
	if password == "" {
		return "", fmt.Errorf("需要 LLM_GATEWAY_ADMIN_PASSWORD")
	}
	payload, _ := json.Marshal(map[string]string{"username": user, "password": password})
	body, _, err := callGateway(gateway, "", http.MethodPost, "/api/auth/token", payload)
	if err != nil {
		return "", err
	}
	var doc struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		return "", fmt.Errorf("解析 token 响应失败：%w（body=%.200s）", err, body)
	}
	if doc.Token != "" {
		return doc.Token, nil
	}
	if doc.AccessToken != "" {
		return doc.AccessToken, nil
	}
	return "", fmt.Errorf("响应里没有 token（body=%.200s）", body)
}

// callGateway 发一次管理面请求。
func callGateway(gateway, token, method, path string, payload []byte) (string, int, error) {
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, strings.TrimRight(gateway, "/")+path, reader)
	if err != nil {
		return "", 0, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", resp.StatusCode, err
	}
	return string(raw), resp.StatusCode, nil
}

// knownKinds 列出已知运行时种类（给用法提示用）。
func knownKinds() string {
	var out []string
	for _, rt := range localservice.KnownRuntimes() {
		out = append(out, rt.Kind)
	}
	return strings.Join(out, ", ")
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
