package rental

import (
	"net/http"
	"testing"
	"time"
)

// TestPaymentDoesNotRecalculateHistoricalFees 老锚点周期单收款只改已收状态，
// 不能把历史 water_fee/total_amount 按新口径重算，也不能与 bill_items 明细失配。
func TestPaymentDoesNotRecalculateHistoricalFees(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("HPAY", 1000, 100)
	bill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-10", RoomNo: "HPAY",
		CoverageStart: "2026-10-16", CoverageEnd: "2027-01-15", BillingAnchorDay: 16,
		PayCycle: payCycleQuarterly, CycleBilling: true, WaterMode: waterModeMonthly, WaterPrice: 40,
		WaterFee: 40, TotalAmount: 40, Payable: 40, Status: billStatusUnpaid,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&BillItem{UserID: env.adminID, LedgerID: env.personalLedger, BillID: bill.ID,
		FeeKey: feeKeyWater, Name: "水费（包月）", Kind: feeKindFixed, Amount: 40, Cycle: payCycleQuarterly}).Error; err != nil {
		t.Fatal(err)
	}
	w := env.do(http.MethodPost, "/api/rental/bills/"+itoa(bill.ID)+"/pay", map[string]interface{}{"amount": 40})
	if w.Code != http.StatusOK {
		t.Fatalf("收款: %d %s", w.Code, w.Body.String())
	}
	var got Bill
	if err := env.db.First(&got, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.WaterFee != 40 || got.TotalAmount != 40 || got.Status != billStatusPaid {
		t.Errorf("收款后历史费用应保持 40/40 且状态已缴清，实得 water=%v total=%v status=%s", got.WaterFee, got.TotalAmount, got.Status)
	}
	var item BillItem
	env.db.Where("bill_id = ? AND fee_key = ?", bill.ID, feeKeyWater).First(&item)
	if item.Amount != 40 {
		t.Errorf("明细金额应保持 40，实得 %v", item.Amount)
	}
}

// TestBackfillBillCoverageCompatibility 空 coverage 的老账按真实口径回填：
// 非锚点月/自定义月费不扩成多个月，整单周期单才按 PayCycle 扩。
func TestBackfillBillCoverageCompatibility(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("HCOV", 1000, 100)
	makeBill := func(period string, cycle string, cycleBilling bool, extra float64) Bill {
		b := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: period, RoomNo: "HCOV",
			PayCycle: cycle, CycleBilling: cycleBilling, WaterFee: 50, ExtraAmount: extra, TotalAmount: 50 + extra, Status: billStatusUnpaid}
		if err := env.db.Create(&b).Error; err != nil {
			t.Fatal(err)
		}
		return b
	}
	plain := makeBill("2026-10", payCycleQuarterly, false, 50) // 非锚点月 + 自定义月费
	whole := makeBill("2026-11", payCycleQuarterly, true, 0)   // 整单周期纯水电
	if err := backfillBillCoverage(env.db); err != nil {
		t.Fatal(err)
	}
	var b Bill
	env.db.First(&b, plain.ID)
	if b.CoverageStart != "2026-10" || b.CoverageEnd != "2026-10" {
		t.Errorf("非锚点月应回填单月，实得 %q ~ %q", b.CoverageStart, b.CoverageEnd)
	}
	var wholeBill Bill
	env.db.Where("id = ?", whole.ID).First(&wholeBill)
	if wholeBill.CoverageStart != "2026-11" || wholeBill.CoverageEnd != "2027-01" {
		t.Errorf("整单季付纯水电应回填三个月，实得 %q ~ %q", wholeBill.CoverageStart, wholeBill.CoverageEnd)
	}
}

// TestBackfillBillDepositSnapshots 旧 deposit:1/2 明细回填成账单快照。
func TestBackfillBillDepositSnapshots(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("HDEP", 1000, 100)
	b := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-10", RoomNo: "HDEP",
		PayCycle: payCycleMonthly, DepositFee: 3200, TotalAmount: 3200, Status: billStatusUnpaid}
	if err := env.db.Create(&b).Error; err != nil {
		t.Fatal(err)
	}
	for i, it := range []DepositItem{{Name: "租房押金", Amount: 3000}, {Name: "钥匙押金", Amount: 200}} {
		key := "deposit:1"
		if i == 1 {
			key = "deposit:2"
		}
		if err := env.db.Create(&BillItem{UserID: env.adminID, LedgerID: env.personalLedger, BillID: b.ID,
			FeeKey: key, Name: it.Name, Kind: feeKindFixed, Amount: it.Amount, Cycle: payCycleMonthly}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := backfillBillDepositSnapshots(env.db); err != nil {
		t.Fatal(err)
	}
	var got Bill
	env.db.First(&got, b.ID)
	if len(got.DepositItems) != 2 || got.DepositItems[0].Name != "租房押金" || got.DepositItems[1].Amount != 200 {
		t.Errorf("押金快照回填不正确: %#v", got.DepositItems)
	}
}

// TestMeterPartialUpdatePreservesAmounts 旧客户端只改备注/读数时，金额字段未传必须保留。
func TestMeterPartialUpdatePreservesAmounts(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("HMTR", 1000, 100)
	w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-10", "water": 120, "elec": 300, "gas": 80,
		"bill_water_amount": 88.5, "bill_elec_amount": 215.4, "bill_gas_amount": 120,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("首次抄表: %d %s", w.Code, w.Body.String())
	}
	w = env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-10", "note": "只改备注",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("部分更新: %d %s", w.Code, w.Body.String())
	}
	var rec MeterRecord
	env.db.Where("room_id = ? AND period = ?", roomID, "2026-10").First(&rec)
	if rec.BillWaterAmount != 88.5 || rec.BillElecAmount != 215.4 || rec.BillGasAmount != 120 {
		t.Errorf("部分更新不应清空金额，实得 %v/%v/%v", rec.BillWaterAmount, rec.BillElecAmount, rec.BillGasAmount)
	}
}

// TestBillEditDoesNotOverwriteMeterAmountsWhenNotSent 老账单编辑只改备注时，
// 不能用账单旧 0 金额覆盖台账已填的官方账单金额。
func TestBillEditDoesNotOverwriteMeterAmountsWhenNotSent(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("HEDIT", 1000, 100)
	env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomID, "period": "2026-10", "water": 120, "bill_water_amount": 88.5,
	})
	bill := createBillWith(t, env, roomID, "2026-10", map[string]interface{}{"water_now": 120, "bill_water_amount": 0})
	w := env.do(http.MethodPut, "/api/rental/bills/"+itoa(uint(num(bill["id"]))), map[string]interface{}{
		"room_id": roomID, "period": "2026-10", "remark": "只改备注",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("编辑账单: %d %s", w.Code, w.Body.String())
	}
	var rec MeterRecord
	env.db.Where("room_id = ? AND period = ?", roomID, "2026-10").First(&rec)
	if rec.BillWaterAmount != 88.5 {
		t.Errorf("未显式传金额时台账金额应保留 88.5，实得 %v", rec.BillWaterAmount)
	}
}

// TestFirstPartialMultiMonthCycleContinues 首期短周期后，下一张季付单从实际结束日次日接上。
func TestFirstPartialMultiMonthCycleContinues(t *testing.T) {
	env := setupEnv(t)
	room := seedAnchorRoom(t, env, "HCYC", 1000, 16, payCycleQuarterly, "2026-10-20")
	first := createBillFor(t, env, room.ID, "2026-10")
	if first["coverage_end"] != "2026-11-15" {
		t.Fatalf("首期应短收至 11-15，实得 %v", first["coverage_end"])
	}
	second := createBillFor(t, env, room.ID, "2026-11")
	if second["coverage_start"] != "2026-11-16" || second["coverage_end"] != "2027-02-15" {
		t.Errorf("第二张季付单应接 11-16~2027-02-15，实得 %v ~ %v", second["coverage_start"], second["coverage_end"])
	}
	if num(second["rent"]) != 3000 {
		t.Errorf("第二张季付单租金应为 3000，实得 %v", second["rent"])
	}
}

// TestNextPaymentDueUsesEndOfPeriodAndFirstPeriod 提醒账期不跳过首期，缴费日期为期末次日。
func TestNextPaymentDueUsesEndOfPeriodAndFirstPeriod(t *testing.T) {
	env := setupEnv(t)
	room := seedAnchorRoom(t, env, "HDUE", 1000, 16, payCycleMonthly, "2026-10-16")
	cfg := effectiveRoomBilling(env.db, room)
	for _, today := range []time.Time{
		time.Date(2026, 10, 20, 0, 0, 0, 0, time.Local),
		time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local),
	} {
		item := nextPaymentDue(env.db, room, cfg, today)
		if item == nil {
			t.Fatal("应产生首期提醒")
		}
		if item.Period != "2026-10" || item.DueDate != "2026-11-16" {
			t.Errorf("今天 %s 的首期提醒应为 2026-10 / 2026-11-16，实得 %s / %s", today.Format("2006-01-02"), item.Period, item.DueDate)
		}
	}
}

// TestVacantHistoricalBillDoesNotUseOldTenant 空置房补退租很久以后的历史单，
// 不能套用旧租户姓名、季付周期与锚点。
func TestVacantHistoricalBillDoesNotUseOldTenant(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("HVAC", 1000, 100)
	oldTenant := Tenant{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, Name: "旧租客",
		Active: true, MoveInDate: "2026-09-01", MoveOutDate: "2026-09-30", PayCycle: payCycleQuarterly, BillingAnchorDay: 16}
	if err := env.db.Create(&oldTenant).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&Tenant{}).Where("id = ?", oldTenant.ID).Update("active", false).Error; err != nil {
		t.Fatal(err)
	}
	bill := createBillFor(t, env, roomID, "2026-10")
	if bill["tenant_name"] != "" || bill["pay_cycle"] != payCycleMonthly || bill["billing_anchor_day"] != float64(1) {
		t.Errorf("空置历史单不应继承旧租户设置，实得 tenant=%v cycle=%v anchor=%v", bill["tenant_name"], bill["pay_cycle"], bill["billing_anchor_day"])
	}
}

// TestSanitizeCustomMeterHistory 老自定义表冲突 FeeKey 清空，旧读数 Last 链重算。
func TestSanitizeCustomMeterHistory(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("HCM", 1000, 100)
	m := CustomMeter{UserID: env.adminID, LedgerID: env.personalLedger, Name: "老水表", Unit: "吨", FeeKey: feeKeyWater, RoomID: roomID, Enabled: true, SplitByHead: true}
	if err := env.db.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	for _, r := range []CustomMeterReading{
		{LedgerID: env.personalLedger, MeterID: m.ID, Period: "2026-10", Last: 999, Now: 100},
		{LedgerID: env.personalLedger, MeterID: m.ID, Period: "2026-11", Last: 0, Now: 160},
	} {
		if err := env.db.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := sanitizeCustomMeterHistory(env.db); err != nil {
		t.Fatal(err)
	}
	var got CustomMeter
	env.db.First(&got, m.ID)
	if got.FeeKey != "" {
		t.Errorf("冲突内置键应被清空，实得 %q", got.FeeKey)
	}
	var rows []CustomMeterReading
	env.db.Where("meter_id = ?", m.ID).Order("period ASC").Find(&rows)
	if len(rows) != 2 || rows[0].Last != 0 || rows[1].Last != 100 {
		t.Errorf("读数 Last 链应重算为 0/100，实得 %#v", rows)
	}
}

// TestCustomReadingPartialUpdatePreservesNow 自定义表只改金额时不能把原读数清零。
func TestCustomReadingPartialUpdatePreservesNow(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("HCR", 1000, 100)
	m := CustomMeter{UserID: env.adminID, LedgerID: env.personalLedger, Name: "热水器", Unit: "度", RoomID: roomID, Enabled: true, SplitByHead: true}
	if err := env.db.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	upsertCustomReading(t, env, m.ID, "2026-10", map[string]interface{}{"now": 100, "amount": 50})
	upsertCustomReading(t, env, m.ID, "2026-10", map[string]interface{}{"amount": 300})
	var rec CustomMeterReading
	env.db.Where("meter_id = ? AND period = ?", m.ID, "2026-10").First(&rec)
	if rec.Now != 100 || rec.Amount != 300 {
		t.Errorf("部分更新应保留 now=100、amount=300，实得 now=%v amount=%v", rec.Now, rec.Amount)
	}
	upsertCustomReading(t, env, m.ID, "2026-11", map[string]interface{}{"now": 160})
	var next CustomMeterReading
	env.db.Where("meter_id = ? AND period = ?", m.ID, "2026-11").First(&next)
	if next.Last != 100 {
		t.Errorf("下期 Last 应沿用上期 now=100，实得 %v", next.Last)
	}
}

// TestBackfillLegacyCustomMeterAllocations 老账期已有自定义表账单时，回填快照锁住份额。
func TestBackfillLegacyCustomMeterAllocations(t *testing.T) {
	env := setupEnv(t)
	roomA := env.seedRoom("HCA", 1000, 100)
	roomB := env.seedRoom("HCB", 1000, 100)
	m := CustomMeter{UserID: env.adminID, LedgerID: env.personalLedger, Name: "热水器电费", Unit: "度", FeeKey: "heater", RoomIDs: []uint{roomA, roomB}, Enabled: true, SplitByHead: true}
	if err := env.db.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	b := Bill{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomA, Period: "2026-10", RoomNo: "HCA", PayCycle: payCycleMonthly, Status: billStatusUnpaid}
	if err := env.db.Create(&b).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&BillItem{UserID: env.adminID, LedgerID: env.personalLedger, BillID: b.ID,
		FeeKey: "heater", Name: m.Name, Kind: feeKindMeter, Amount: 100, Cycle: payCycleMonthly}).Error; err != nil {
		t.Fatal(err)
	}
	if err := backfillLegacyCustomMeterAllocations(env.db, m); err != nil {
		t.Fatal(err)
	}
	var alloc CustomMeterAllocation
	env.db.Where("meter_id = ? AND period = ?", m.ID, "2026-10").First(&alloc)
	if alloc.TotalAmount != 100 {
		t.Errorf("老账期快照总额应为已开票份额 100，实得 %v", alloc.TotalAmount)
	}
	items := customMeterCharges(env.db, &Room{ID: roomB, LedgerID: env.personalLedger}, "2026-10")
	if len(items) != 0 {
		t.Errorf("老账期未开票房间不应事后补摊，实得 %#v", items)
	}
}
