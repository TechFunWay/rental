package rental

import (
	"bytes"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestCustomMeterReadingExportXLSXTextDates(t *testing.T) {
	env := setupEnv(t)
	body := map[string]interface{}{
		"meter_name": "公摊/热水表",
		"columns":    []string{"账期", "本期读数", "抄表时间"},
		"rows":       [][]string{{"2026-12", "12.5", "2026-12-26"}, {"2026-11", "10", "2026-11-26"}},
	}
	w := env.do(http.MethodPost, "/api/rental/custom-meter-readings/export", body)
	if w.Code != http.StatusOK {
		t.Fatalf("export = %d %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != xlsxMimeType {
		t.Fatalf("content-type = %q", ct)
	}
	cd := w.Header().Get("Content-Disposition")
	if !regexp.MustCompile(`_\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2}\.xlsx`).MatchString(cd) {
		t.Fatalf("content-disposition = %q", cd)
	}
	// 文件名里的斜杠必须被剔除，不能形成路径或包含未编码的 /。
	if strings.Contains(cd, "公摊/热水") || strings.Contains(cd, "%2F") {
		t.Fatalf("unsafe filename = %q", cd)
	}
	records, err := readXLSXRecords(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("read xlsx: %v", err)
	}
	if len(records) != 3 || records[1][0] != "2026-12" || records[1][2] != "2026-12-26" {
		t.Fatalf("records = %#v", records)
	}
}

func TestCustomMeterReadingExportValidation(t *testing.T) {
	env := setupEnv(t)
	cases := []map[string]interface{}{
		{"meter_name": "表", "columns": []string{}, "rows": [][]string{}},
		{"meter_name": "表", "columns": []string{"账期", ""}, "rows": [][]string{}},
		{"meter_name": "表", "columns": []string{"账期", "读数"}, "rows": [][]string{{"2026-12"}}},
	}
	for i, body := range cases {
		w := env.do(http.MethodPost, "/api/rental/custom-meter-readings/export", body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("case %d = %d %s, want 400", i, w.Code, w.Body.String())
		}
	}
}
