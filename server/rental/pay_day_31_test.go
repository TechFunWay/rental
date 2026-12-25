package rental

// 缴费日 29-31（2026-12-24 粉丝反馈）：允许设置并在小月按月末回退。

import (
	"testing"
	"time"
)

func TestDateInMonthClampsToMonthEnd(t *testing.T) {
	cases := []struct {
		y    int
		m    time.Month
		d    int
		want string
	}{
		{2026, time.January, 31, "2026-01-31"},
		{2026, time.February, 31, "2026-02-28"},
		{2028, time.February, 30, "2028-02-29"},
		{2026, time.April, 31, "2026-04-30"},
		{2026, time.May, 29, "2026-05-29"},
	}
	for _, tc := range cases {
		if got := dateInMonth(tc.y, tc.m, tc.d).Format("2006-01-02"); got != tc.want {
			t.Errorf("dateInMonth(%d,%d,%d)=%s, want %s", tc.y, tc.m, tc.d, got, tc.want)
		}
	}
}

func TestPayDayValidationAllowsUpTo31(t *testing.T) {
	if msg := validateTenantBilling("", 0, 0, "", 31, 3); msg != "" {
		t.Fatalf("缴费日 31 应合法: %s", msg)
	}
	if msg := validateTenantBilling("", 0, 0, "", 32, 3); msg == "" {
		t.Fatalf("缴费日 32 应拒绝")
	}
	if clampPayDay(31) != 31 {
		t.Fatalf("clampPayDay(31) 不应被夹到 28")
	}
	if anchorDayClamp(31) != 28 {
		t.Fatalf("出账日锚点仍应夹到 28")
	}
}
