package reportrollup

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestTabularWorkbookPreservesValues(t *testing.T) {
	buf, err := TabularWorkbook([]string{"用户", "消耗"}, [][]any{{"=1+1 & X", int64(25)}, {"乙", "0003"}}, "t · 2026-12-24")
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(buf), int64(len(buf)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := z.Open("xl/worksheets/sheet1.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	xml, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"用户", "=1+1 &amp; X", "<v>25</v>", ">0003</t>"} {
		if !strings.Contains(string(xml), part) {
			t.Errorf("missing %q", part)
		}
	}
	if strings.Contains(string(xml), "<f>") {
		t.Error("unsafe formula")
	}
	if _, err = TabularWorkbook([]string{"a"}, [][]any{{1, 2}}, ""); err == nil {
		t.Fatal("ragged spreadsheet")
	}
}
