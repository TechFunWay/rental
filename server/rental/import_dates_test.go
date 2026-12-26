package rental

import "testing"

func TestNormalizeImportDateFormats(t *testing.T) {
	good := []struct{ raw, want string }{
		{"2026-12-26", "2026-12-26"},
		{"2026/12/26", "2026-12-26"},
		{"2026/12/26 0:00:00", "2026-12-26"},
		{"2026/12/26 00:00:00", "2026-12-26"},
		{"2026年12月26日", "2026-12-26"},
		{"2026年12月26日 15:43:12", "2026-12-26"},
		{"2026.12.26", "2026-12-26"},
		{"2026-12-26 15:43:12", "2026-12-26"},
		{"2026/12/26 15:43:12", "2026-12-26"},
		{"2026-12-26 15:43", "2026-12-26"},
		{"2026-12-26T15:43:12", "2026-12-26"},
		{"2026-12-26T15:43:12.000+08:00", "2026-12-26"},
		{"2026-12-26T15:43:12+0800", "2026-12-26"},
		{"2026-12-26T15:43:12Z", "2026-12-26"},
		{"20261226", "2026-12-26"},
		{"46382", "2026-12-26"},
		{"46382.5", "2026-12-26"},
		{"26-Dec-2026", "2026-12-26"},
	}
	for _, tt := range good {
		got, ok := normalizeImportDate(tt.raw)
		if !ok || got != tt.want {
			t.Errorf("normalizeImportDate(%q) = (%q, %v), want (%q, true)", tt.raw, got, ok, tt.want)
		}
	}
	bad := []string{
		"", "not-a-date", "2026-02-30", "2026-13-01", "2026-12",
		"2026.12", "2026-12-26 25:00:00", "2026-12-26 12:60:00",
		"2026-12-26 乱写", "2026-12-26abc", "2026年12月32日", "2026/12/26 00:00:00 备注",
	}
	for _, raw := range bad {
		if got, ok := normalizeImportDate(raw); ok {
			t.Errorf("normalizeImportDate(%q) = (%q, true), want rejected", raw, got)
		}
	}
}

func TestNormalizeImportMonthFormats(t *testing.T) {
	good := []struct{ raw, want string }{
		{"2026-12", "2026-12"},
		{"2026/12", "2026-12"},
		{"2026-12-01", "2026-12"},
		{"2026/12/01", "2026-12"},
		{"2026年12月", "2026-12"},
		{"2026年12月1日", "2026-12"},
		{"2026.12", "2026-12"},
		{"2026-12-01 00:00:00", "2026-12"},
		{"2026/12/1 0:00:00", "2026-12"},
		{"2026年12月1日 00:00:00", "2026-12"},
		{"202612", "2026-12"},
		{"Dec-26", "2026-12"},
		{"Dec 2026", "2026-12"},
		{"46266", "2026-09"},
	}
	for _, tt := range good {
		got, ok := normalizeImportPeriod(tt.raw, "2026-12")
		if !ok || got != tt.want {
			t.Errorf("normalizeImportPeriod(%q) = (%q, %v), want (%q, true)", tt.raw, got, ok, tt.want)
		}
	}
	bad := []string{"2026-13", "2026.13", "2026-02-30", "2026年13月", "not-a-date", "0", "-1", "45292abc"}
	for _, raw := range bad {
		if got, ok := normalizeImportPeriod(raw, "2026-12"); ok {
			t.Errorf("normalizeImportPeriod(%q) = (%q, true), want rejected", raw, got)
		}
	}
	if got, ok := normalizeImportPeriod("", "2026-12"); !ok || got != "2026-12" {
		t.Errorf("empty period = (%q, %v), want default", got, ok)
	}
}