// billing_anchor_test.go — 出账日锚定入住日（2026-12-03 用户需求）。
//
// 用户原话：「人家 10 月 16 号入住的，按月收费的话是 11 月 16 日收、12 月 16 日收，
// 而不是从 1 号到月底。当然也有住不满月的，比如工厂的房间，流动比较大，
// 所以周期支持灵活设置，账单按周期计算」。
//
// 这里考五件事：
//  1. 锚点日 16、月付：2026-10 期覆盖 10-16 ~ 11-15（不是 10-01 ~ 10-31）；
//  2. 锚点 1（默认）：仍是整月，存量行为一分不变；
//  3. 两月付周期可用，覆盖 2 个月；
//  4. 首期入住日不在锚点上时，期初对齐到入住日（不折算）；
//  5. 退租不满整期时按天折算固定费，押金不折。
package rental

import (
	"net/http"
	"testing"
)

// seedAnchorRoom 建一间房 + 在租租户，指定锚点日、周期与入住日期。
func seedAnchorRoom(t *testing.T, env *testEnv, roomNo string, rent float64, anchor int, cycle, moveIn string) *Room {
	t.Helper()
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: roomNo, DefaultRent: rent}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("seed room: %v", err)
	}
	tenant := Tenant{
		UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID,
		Name: "锚点客", Active: true, PayCycle: cycle, PayDay: 0,
		RemindDays: 3, BillingAnchorDay: anchor, MoveInDate: moveIn,
	}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	return &room
}

// TestAnchorDaySixteenCoverage 锚点 16 号：覆盖 10-16 ~ 11-15。
func TestAnchorDaySixteenCoverage(t *testing.T) {
	env := setupEnv(t)
	room := seedAnchorRoom(t, env, "AN01", 1000, 16, payCycleMonthly, "2026-10-16")

	bill := newBillFromRoom(env.db, room, "2026-10")
	if bill.CoverageStart != "2026-10-16" {
		t.Errorf("期初应为 2026-10-16，实得 %q", bill.CoverageStart)
	}
	if bill.CoverageEnd != "2026-11-15" {
		t.Errorf("期末应为 2026-11-15，实得 %q", bill.CoverageEnd)
	}
	// 租金不折算（正好整期）。
	if !almostEqual(bill.Rent, 1000) {
		t.Errorf("整期租金应为 1000，实得 %v", bill.Rent)
	}
}

// TestAnchorDefaultKeepsWholeMonth 锚点 1：仍是整月，存量行为不变。
func TestAnchorDefaultKeepsWholeMonth(t *testing.T) {
	env := setupEnv(t)
	room := seedAnchorRoom(t, env, "AN02", 1000, 1, payCycleMonthly, "2026-10-16")

	bill := newBillFromRoom(env.db, room, "2026-10")
	// 锚点 1 时保持 YYYY-MM 格式（与改造前完全一致）。
	if bill.CoverageStart != "2026-10" || bill.CoverageEnd != "2026-10" {
		t.Errorf("锚点 1 应保持整月格式，实得 %q ~ %q", bill.CoverageStart, bill.CoverageEnd)
	}
	if !almostEqual(bill.Rent, 1000) {
		t.Errorf("租金应为 1000，实得 %v", bill.Rent)
	}
}

// TestBimonthlyCycle 两月付：周期 2 个月，锚点 16 → 覆盖 10-16 ~ 12-15。
func TestBimonthlyCycle(t *testing.T) {
	env := setupEnv(t)
	if got := cycleMonths(payCycleBimonthly); got != 2 {
		t.Fatalf("两月付应覆盖 2 个月，实得 %d", got)
	}
	if got := cycleLabel(payCycleBimonthly); got != "两月付" {
		t.Errorf("标签应为「两月付」，实得 %q", got)
	}
	if got := parsePayCycle("两月付"); got != payCycleBimonthly {
		t.Errorf("中文「两月付」应解析成功，实得 %q", got)
	}

	room := seedAnchorRoom(t, env, "AN03", 1000, 16, payCycleBimonthly, "2026-10-16")
	bill := newBillFromRoom(env.db, room, "2026-10")
	if bill.CoverageStart != "2026-10-16" || bill.CoverageEnd != "2026-12-15" {
		t.Errorf("两月付应覆盖 2026-10-16 ~ 2026-12-15，实得 %q ~ %q", bill.CoverageStart, bill.CoverageEnd)
	}
	// 租金按 2 个月计。
	if !almostEqual(bill.Rent, 2000) {
		t.Errorf("两月付租金应为 2000，实得 %v", bill.Rent)
	}
}

// TestFirstPeriodAlignsToMoveIn 首期入住日不在锚点上：从入住日收到下一锚点前一日，
// 按天折算；下一期仍从锚点日开始，首尾连续、不重叠不留洞。
func TestFirstPeriodAlignsToMoveIn(t *testing.T) {
	env := setupEnv(t)
	// 锚点 16，但 10-20 才入住 → 首期 10-20 ~ 11-15，共 27 天。
	room := seedAnchorRoom(t, env, "AN04", 1000, 16, payCycleMonthly, "2026-10-20")

	bill := newBillFromRoom(env.db, room, "2026-10")
	if bill.CoverageStart != "2026-10-20" || bill.CoverageEnd != "2026-11-15" {
		t.Errorf("首期应覆盖 2026-10-20 ~ 2026-11-15，实得 %q ~ %q", bill.CoverageStart, bill.CoverageEnd)
	}
	if !almostEqual(bill.Rent, 870.97) {
		t.Errorf("首期租金应按 27/31 折算为 870.97，实得 %v", bill.Rent)
	}
	next := newBillFromRoom(env.db, room, "2026-11")
	if next.CoverageStart != "2026-11-16" || next.CoverageEnd != "2026-12-15" {
		t.Errorf("第二期应从锚点 16 连续接上，实得 %q ~ %q", next.CoverageStart, next.CoverageEnd)
	}
	if !almostEqual(next.Rent, 1000) {
		t.Errorf("第二期整期租金应为 1000，实得 %v", next.Rent)
	}
}

// TestProrateOnEarlyCheckout 真实退租流程（Active=false）后建末期单仍按天折算。
func TestProrateOnEarlyCheckout(t *testing.T) {
	env := setupEnv(t)
	room := seedAnchorRoom(t, env, "AN05", 3100, 16, payCycleMonthly, "2026-10-16")
	var tenant Tenant
	if err := env.db.Where("room_id = ?", room.ID).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	// 走了真实退租接口：写 move_out_date 并立即 Active=false。
	w := env.do(http.MethodPost, "/api/rental/tenants/"+itoa(tenant.ID)+"/checkout", map[string]interface{}{
		"move_out_date": "2026-10-31",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("退租: %d %s", w.Code, w.Body.String())
	}

	bill := createBillFor(t, env, room.ID, "2026-10")
	if bill["coverage_end"] != "2026-10-31" {
		t.Errorf("退租后期末应收窄到 2026-10-31，实得 %v", bill["coverage_end"])
	}
	// 16/31 ≈ 0.516 → 3100 × 16/31 = 1600。
	if !almostEqual(num(bill["rent"]), 1600) {
		t.Errorf("租金应按 16/31 折算为 1600，实得 %v", bill["rent"])
	}
}

// TestCoverageRangeShapes 覆盖区间函数的边界：锚点 1 保持 YYYY-MM，
// 锚点 >1 输出 YYYY-MM-DD；短月（2 月）夹紧不出错。
func TestCoverageRangeShapes(t *testing.T) {
	// 锚点 1：整月。
	if s, e := coverageRange("2026-10", 1, 1); s != "2026-10" || e != "2026-10" {
		t.Errorf("锚点 1 月付应为 2026-10 ~ 2026-10，实得 %q ~ %q", s, e)
	}
	if s, e := coverageRange("2026-10", 1, 3); s != "2026-10" || e != "2026-12" {
		t.Errorf("锚点 1 季付应为 2026-10 ~ 2026-12，实得 %q ~ %q", s, e)
	}
	// 锚点 16。
	if s, e := coverageRange("2026-10", 16, 1); s != "2026-10-16" || e != "2026-11-15" {
		t.Errorf("锚点 16 月付应为 10-16 ~ 11-15，实得 %q ~ %q", s, e)
	}
	// 跨年：锚点 16、季付、10 月 → 10-16 ~ 2027-01-15。
	if s, e := coverageRange("2026-10", 16, 3); s != "2026-10-16" || e != "2027-01-15" {
		t.Errorf("跨年季付应为 10-16 ~ 2027-01-15，实得 %q ~ %q", s, e)
	}
	// 短月夹紧：锚点 31 会被夹到 28。
	if s, _ := coverageRange("2026-02", 31, 1); s != "2026-02-28" {
		t.Errorf("锚点 31 应夹到 28，实得 %q", s)
	}
}

// TestBimonthlyConfigAccepted 系统配置与台账设置都接受两月付。
func TestBimonthlyConfigAccepted(t *testing.T) {
	env := setupEnv(t)
	w := env.do(http.MethodPut, "/api/configs", map[string]interface{}{
		"key": "rental_pay_cycle", "value": payCycleBimonthly,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("系统配置保存两月付应成功: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPut, "/api/rental/ledgers/"+itoa(env.personalLedger)+"/settings", map[string]interface{}{
		"settings": map[string]string{"rental_pay_cycle": payCycleBimonthly},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("台账设置保存两月付应成功: %d %s", w.Code, w.Body.String())
	}
}

// TestAnchorFromMoveInDate 登记租户时，没显式给出账日则自动取入住日的「日」。
func TestAnchorFromMoveInDate(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("AN06", 1000, 100)

	w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "16号入住", "move_in_date": "2026-10-16",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("登记: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if got := num(data["billing_anchor_day"]); got != 16 {
		t.Errorf("应自动取入住日的日 16 作为锚点，实得 %v", got)
	}

	// 显式传了就按传的。
	w = env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{
		"room_id": roomID, "name": "显式锚点", "move_in_date": "2026-10-16",
		"billing_anchor_day": 5,
	})
	data = field(t, decodeBody(t, w), "data").(map[string]interface{})
	if got := num(data["billing_anchor_day"]); got != 5 {
		t.Errorf("显式锚点应保留 5，实得 %v", got)
	}
}
