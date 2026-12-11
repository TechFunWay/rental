package rental

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestNormalizeImportPeriod(t *testing.T) {
	tests := []struct {
		name          string
		raw           string
		defaultPeriod string
		want          string
		ok            bool
	}{
		{name: "YYYY-MM", raw: "2026-09", defaultPeriod: "2026-12", want: "2026-09", ok: true},
		{name: "YYYY/MM", raw: "2026/09", defaultPeriod: "2026-12", want: "2026-09", ok: true},
		{name: "YYYY-M", raw: "2026-9", defaultPeriod: "2026-12", want: "2026-09", ok: true},
		{name: "YYYY-MM-DD", raw: "2026-09-01", defaultPeriod: "2026-12", want: "2026-09", ok: true},
		{name: "YYYY/M/D", raw: "2026/9/1", defaultPeriod: "2026-12", want: "2026-09", ok: true},
		{name: "Excel serial", raw: "46266", defaultPeriod: "2026-12", want: "2026-09", ok: true},
		{name: "Excel serial with time", raw: "46266.75", defaultPeriod: "2026-12", want: "2026-09", ok: true},
		{name: "empty defaults current month", raw: "", defaultPeriod: "2026-12", want: "2026-12", ok: true},
		{name: "whitespace defaults current month", raw: "  ", defaultPeriod: "2026-12", want: "2026-12", ok: true},
		{name: "invalid month", raw: "2026-13", defaultPeriod: "2026-12", want: "", ok: false},
		{name: "invalid day", raw: "2026-02-30", defaultPeriod: "2026-12", want: "", ok: false},
		{name: "invalid slash day", raw: "2026/9/31", defaultPeriod: "2026-12", want: "", ok: false},
		{name: "invalid text", raw: "not-a-date", defaultPeriod: "2026-12", want: "", ok: false},
		{name: "zero serial", raw: "0", defaultPeriod: "2026-12", want: "", ok: false},
		{name: "negative serial", raw: "-1", defaultPeriod: "2026-12", want: "", ok: false},
		{name: "serial with suffix", raw: "45292abc", defaultPeriod: "2026-12", want: "", ok: false},
		{name: "NaN", raw: "NaN", defaultPeriod: "2026-12", want: "", ok: false},
		{name: "Inf", raw: "Inf", defaultPeriod: "2026-12", want: "", ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := normalizeImportPeriod(tt.raw, tt.defaultPeriod)
			if ok != tt.ok || got != tt.want {
				t.Fatalf("normalizeImportPeriod(%q, %q) = (%q, %v), want (%q, %v)", tt.raw, tt.defaultPeriod, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestBillImportNormalizesCommonPeriodFormats(t *testing.T) {
	env := setupEnv(t)
	tests := []struct {
		room   string
		period string
		want   string
	}{
		{room: "FMT01", period: "2026-09", want: "2026-09"},
		{room: "FMT02", period: "2026/09", want: "2026-09"},
		{room: "FMT03", period: "2026-9", want: "2026-09"},
		{room: "FMT04", period: "2026-09-01", want: "2026-09"},
		{room: "FMT05", period: "2026/9/1", want: "2026-09"},
		{room: "FMT06", period: "46266", want: "2026-09"},
		{room: "FMT07", period: "", want: time.Now().Format("2006-01")},
	}
	rows := make([]string, 0, len(tests))
	for _, tt := range tests {
		row := make([]string, len(billColumns))
		row[0], row[1], row[2], row[3] = tt.room, "格式租户", tt.period, "1000"
		rows = append(rows, strings.Join(row, ","))
	}
	csvText := strings.Join(billColumns, ",") + "\n" + strings.Join(rows, "\n") + "\n"
	w := uploadCSVBytes(t, env, "/api/rental/import", []byte(csvText))
	if w.Code != http.StatusOK {
		t.Fatalf("import status = %d, want 200: %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if data["failed"].(float64) != 0 || data["created"].(float64) != float64(len(tests)) {
		t.Fatalf("import result = %v, want failed=0 created=%d", data, len(tests))
	}
	for _, tt := range tests {
		var bill Bill
		if err := env.db.Where("room_no = ?", tt.room).First(&bill).Error; err != nil {
			t.Fatalf("find bill for %s: %v", tt.room, err)
		}
		if bill.Period != tt.want {
			t.Errorf("%s period = %q, want %q", tt.room, bill.Period, tt.want)
		}
	}
}

func TestBillImportInvalidPeriodKeepsRawValueAndLine(t *testing.T) {
	env := setupEnv(t)
	badPeriod := "2026/13/1 "
	rows := [][]string{
		{"LINE01", "合法租户", "2026-10", "1000", "0", "0", "0", "0", "0", "0", "5", "1.2", "3.5", "0", "0", "0", "", "按吨", "月付"},
		{"BADLINE", "错误租户", badPeriod, "1000", "0", "0", "0", "0", "0", "0", "5", "1.2", "3.5", "0", "0", "0", "", "按吨", "月付"},
		{"LINE02", "合法租户", "2026/11/1", "1000", "0", "0", "0", "0", "0", "0", "5", "1.2", "3.5", "0", "0", "0", "", "按吨", "月付"},
	}
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, strings.Join(row, ","))
	}
	csvText := strings.Join(billColumns, ",") + "\n" + strings.Join(lines, "\n") + "\n"
	w := uploadCSVBytes(t, env, "/api/rental/import", []byte(csvText))
	if w.Code != http.StatusOK {
		t.Fatalf("import status = %d, want 200: %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if data["failed"].(float64) != 1 || data["created"].(float64) != 2 {
		t.Fatalf("import result = %v, want failed=1 created=2", data)
	}
	errors := data["errors"].([]interface{})
	if len(errors) != 1 {
		t.Fatalf("errors = %v, want one row error", errors)
	}
	rowError := errors[0].(map[string]interface{})
	if rowError["line"].(float64) != 3 {
		t.Fatalf("error line = %v, want 3", rowError["line"])
	}
	reason := rowError["reason"].(string)
	if !strings.Contains(reason, badPeriod) {
		t.Fatalf("error reason %q does not preserve raw value %q", reason, badPeriod)
	}
	var badBills int64
	if err := env.db.Model(&Bill{}).Where("room_no = ?", "BADLINE").Count(&badBills).Error; err != nil {
		t.Fatal(err)
	}
	if badBills != 0 {
		t.Fatalf("invalid row created %d bills, want 0", badBills)
	}
	var line2 Bill
	if err := env.db.Where("room_no = ?", "LINE02").First(&line2).Error; err != nil {
		t.Fatal(err)
	}
	if line2.Period != "2026-11" {
		t.Fatalf("LINE02 period = %q, want 2026-11", line2.Period)
	}
}

func TestBillImportTemplateMentionsSupportedPeriodFormats(t *testing.T) {
	env := setupEnv(t)
	w := doJSON(env.r, http.MethodGet, "/api/rental/template", env.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("template status = %d, want 200: %s", w.Code, w.Body.String())
	}
	for _, want := range []string{"YYYY-MM", "YYYY/MM", "YYYY-M", "YYYY-MM-DD", "YYYY/M/D", "Excel 日期序列号", "留空默认当前月"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("template does not mention %q", want)
		}
	}
}
