// tenant_transfer_test.go — 换房（转房）集成测试。
package rental

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func transferTestTenant(t *testing.T, env *testEnv, roomID uint, body map[string]interface{}) uint {
	t.Helper()
	payload := map[string]interface{}{
		"room_id": roomID, "name": "换房租户", "phone": "13800001111", "id_card": "520102199001011234",
		"address": "贵阳市某路 1 号", "emergency_contact": "李四", "emergency_phone": "13900002222",
		"move_in_date": "2026-11-01", "deposit": 2000,
		"deposit_items": []DepositItem{{Name: "租房押金", Amount: 1500}, {Name: "钥匙押金", Amount: 500}},
		"tags":          []string{"长租"},
	}
	for k, v := range body {
		payload[k] = v
	}
	w := env.do(http.MethodPost, "/api/rental/tenants", payload)
	if w.Code != http.StatusOK {
		t.Fatalf("create transfer tenant: %d %s", w.Code, w.Body.String())
	}
	return uint(field(t, decodeBody(t, w), "data", "id").(float64))
}

func seedTransferFile(t *testing.T, root, rel string, content []byte) string {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(abs, content, 0o640); err != nil {
		t.Fatalf("write file: %v", err)
	}
	return abs
}

func TestTenantTransferProratesBillsAndMovesProfile(t *testing.T) {
	env := setupEnv(t)
	attRoot := t.TempDir()
	conRoot := t.TempDir()
	attachmentsDirOverride = attRoot
	contractsDirOverride = conRoot
	t.Cleanup(func() { attachmentsDirOverride = ""; contractsDirOverride = "" })

	roomA := env.seedRoom("TA1", 1000, 100)
	roomB := env.seedRoom("TA2", 1200, 200)
	tenantID := transferTestTenant(t, env, roomA, map[string]interface{}{"move_in_date": "2026-11-01"})

	// 成员、附件（含押金单）、合同、常设费用都要随迁。
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/members", tenantID), map[string]interface{}{
		"name": "同住家属", "relation": "配偶", "move_in_date": "2026-11-01",
	}); w.Code != http.StatusOK {
		t.Fatalf("create member: %d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/fee-items", tenantID), map[string]interface{}{
		"name": "停车费", "amount": 150, "cycle": "monthly", "enabled": true,
	}); w.Code != http.StatusOK {
		t.Fatalf("create fee item: %d %s", w.Code, w.Body.String())
	}
	ledgerDir := fmt.Sprintf("ledger-%d/2026/11/01", env.personalLedger)
	attRel := ledgerDir + "/att-1.jpg"
	conRel := ledgerDir + "/con-1.pdf"
	seedTransferFile(t, attRoot, attRel, []byte("deposit-photo"))
	seedTransferFile(t, conRoot, conRel, []byte("%PDF-contract"))
	if err := env.db.Create(&TenantAttachment{
		UserID: env.adminID, LedgerID: env.personalLedger, TenantID: tenantID,
		FileName: "押金单.jpg", FilePath: attRel, FileSize: 13, MimeType: "image/jpeg", Label: attachmentLabelDeposit,
	}).Error; err != nil {
		t.Fatalf("seed attachment: %v", err)
	}
	if err := env.db.Create(&Contract{
		UserID: env.adminID, LedgerID: env.personalLedger, TenantID: tenantID,
		FileName: "合同.pdf", FilePath: conRel, FileSize: 13, MimeType: "application/pdf",
	}).Error; err != nil {
		t.Fatalf("seed contract: %v", err)
	}

	// 预览：旧房 10 天 / 新房 21 天（11-01~11-30 含首尾 30 天）。
	pw := env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/transfer/preview?switch_date=2026-11-10&new_room_id=%d", tenantID, roomB), nil)
	if pw.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", pw.Code, pw.Body.String())
	}
	pdata := field(t, decodeBody(t, pw), "data").(map[string]interface{})
	oldCycle := pdata["old_cycle"].(map[string]interface{})
	if got := num(oldCycle["rent_reference"]); got != 333.33 {
		t.Errorf("旧房 10 天租金参考 = %v, want 333.33", got)
	}
	if got := num(oldCycle["days"]); got != 10 {
		t.Errorf("旧房折算天数 = %v, want 10", got)
	}
	newCycle := pdata["new_cycle"].(map[string]interface{})
	if got := num(newCycle["rent_reference"]); got != 840 {
		t.Errorf("新房 21 天租金参考 = %v, want 840", got)
	}
	if got := len(pdata["available_rooms"].([]interface{})); got != 1 {
		t.Errorf("可选新房源 = %d, want 1", got)
	}

	// 确认换房。
	cw := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/transfer", tenantID), map[string]interface{}{
		"new_room_id": roomB, "switch_date": "2026-11-10",
		"final_reading":   map[string]interface{}{"water": 100.0, "elec": 250.0, "gas": 12.0},
		"auto_calc_fees":  true,
		"rent_fee":        333.33,
		"init_water":      100.0,
		"init_elec":       250.0,
		"init_gas":        12.0,
		"create_new_bill": true,
		"note":            "租客中途换房",
	})
	if cw.Code != http.StatusOK {
		t.Fatalf("transfer: %d %s", cw.Code, cw.Body.String())
	}
	cd := field(t, decodeBody(t, cw), "data").(map[string]interface{})
	newTenantID := uint(num(cd["new_tenant_id"]))
	if newTenantID == 0 {
		t.Fatalf("new_tenant_id missing: %s", cw.Body.String())
	}
	if got := num(cd["copied_members"]); got != 1 {
		t.Errorf("copied_members = %v, want 1", got)
	}
	if got := num(cd["copied_attachments"]); got != 1 {
		t.Errorf("copied_attachments = %v, want 1", got)
	}
	if got := num(cd["copied_contracts"]); got != 1 {
		t.Errorf("copied_contracts = %v, want 1", got)
	}
	if got := num(cd["copied_fee_items"]); got != 1 {
		t.Errorf("copied_fee_items = %v, want 1", got)
	}
	if got := num(cd["deposit_carried"]); got != 2000 {
		t.Errorf("deposit_carried = %v, want 2000", got)
	}

	var oldTenant Tenant
	if err := env.db.First(&oldTenant, tenantID).Error; err != nil {
		t.Fatalf("load old tenant: %v", err)
	}
	if oldTenant.Active || oldTenant.MoveOutDate != "2026-11-10" {
		t.Errorf("旧租户应已退租：active=%v move_out=%s", oldTenant.Active, oldTenant.MoveOutDate)
	}
	if !strings.Contains(oldTenant.Notes, "换房") {
		t.Errorf("旧租户备注未留换房去向：%s", oldTenant.Notes)
	}
	var oldMembers []TenantMember
	env.db.Where("tenant_id = ?", tenantID).Find(&oldMembers)
	if len(oldMembers) != 1 || oldMembers[0].Active || oldMembers[0].MoveOutDate != "2026-11-10" {
		t.Errorf("旧成员未标记搬离：%+v", oldMembers)
	}

	var settlement CheckoutSettlement
	if err := env.db.Where("tenant_id = ?", tenantID).First(&settlement).Error; err != nil {
		t.Fatalf("load settlement: %v", err)
	}
	if settlement.MoveOutDate != "2026-11-10" {
		t.Errorf("结算退租日 = %s", settlement.MoveOutDate)
	}
	if settlement.DepositReceived != 0 {
		t.Errorf("押金随迁，旧结算不应退押金：%v", settlement.DepositReceived)
	}
	if settlement.RentFee != 333.33 {
		t.Errorf("结算租金 = %v, want 333.33", settlement.RentFee)
	}
	if settlement.WaterFee <= 0 || settlement.ElectricityFee <= 0 || settlement.GasFee <= 0 {
		t.Errorf("末表费用未按读数算出：水 %v 电 %v 气 %v", settlement.WaterFee, settlement.ElectricityFee, settlement.GasFee)
	}
	if !strings.Contains(settlement.Note, "随迁") || !strings.Contains(settlement.Note, "租客中途换房") {
		t.Errorf("结算备注不对：%s", settlement.Note)
	}
	if settlement.DueAmount != round2(settlement.RentFee+settlement.WaterFee+settlement.ElectricityFee+settlement.GasFee) {
		t.Errorf("应补 = %v，与费用合计不一致", settlement.DueAmount)
	}

	var newTenant Tenant
	if err := env.db.First(&newTenant, newTenantID).Error; err != nil {
		t.Fatalf("load new tenant: %v", err)
	}
	if newTenant.RoomID != roomB || !newTenant.Active || newTenant.MoveInDate != "2026-11-10" {
		t.Errorf("新租户房源/状态/入住日不对：%+v", newTenant)
	}
	if newTenant.Name != "换房租户" || newTenant.Phone != "13800001111" || newTenant.IDCard != "520102199001011234" ||
		newTenant.Address != "贵阳市某路 1 号" || newTenant.EmergencyContact != "李四" || newTenant.EmergencyPhone != "13900002222" {
		t.Errorf("新租户资料未完整复制：%+v", newTenant)
	}
	if newTenant.Deposit != 2000 || len(newTenant.DepositItems) != 2 || len(newTenant.Tags) != 1 {
		t.Errorf("押金/押金明细/标签未随迁：deposit=%v items=%d tags=%v", newTenant.Deposit, len(newTenant.DepositItems), newTenant.Tags)
	}
	if newTenant.InitWater != 100 || newTenant.InitElec != 250 || newTenant.InitGas != 12 {
		t.Errorf("新房入住底数 = %v/%v/%v", newTenant.InitWater, newTenant.InitElec, newTenant.InitGas)
	}
	if newTenant.BillingAnchorDay != 1 {
		t.Errorf("新房出账锚点 = %d, want 1", newTenant.BillingAnchorDay)
	}
	var newAtt []TenantAttachment
	env.db.Where("tenant_id = ?", newTenantID).Find(&newAtt)
	if len(newAtt) != 1 || newAtt[0].FilePath == attRel {
		t.Fatalf("附件未复制：%+v", newAtt)
	}
	if b, err := os.ReadFile(attachmentAbsPath(newAtt[0].FilePath)); err != nil || string(b) != "deposit-photo" {
		t.Errorf("复制后的附件内容不对：%v %q", err, string(b))
	}
	var newContracts []Contract
	env.db.Where("tenant_id = ?", newTenantID).Find(&newContracts)
	if len(newContracts) != 1 {
		t.Fatalf("合同未复制：%+v", newContracts)
	}
	if b, err := os.ReadFile(contractAbsPath(newContracts[0].FilePath)); err != nil || string(b) != "%PDF-contract" {
		t.Errorf("复制后的合同内容不对：%v %q", err, string(b))
	}
	var newFees []TenantFeeItem
	env.db.Where("tenant_id = ?", newTenantID).Find(&newFees)
	if len(newFees) != 1 || newFees[0].Name != "停车费" {
		t.Errorf("常设费用未复制：%+v", newFees)
	}

	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", roomB, "2026-11").First(&bill).Error; err != nil {
		t.Fatalf("新房首期账单未生成：%v", err)
	}
	if bill.CoverageStart != "2026-11-10" || bill.CoverageEnd != "2026-11-30" {
		t.Errorf("新房首期覆盖区间 = %s ~ %s", bill.CoverageStart, bill.CoverageEnd)
	}
	if bill.Rent != 840 {
		t.Errorf("新房首期租金 = %v, want 840（21/30）", bill.Rent)
	}
	if bill.DepositFee != 0 {
		t.Errorf("押金随迁，首期账单不应再收押金：%v", bill.DepositFee)
	}
	if bill.WaterFee != 0 || bill.ElecFee != 0 || bill.GasFee != 0 {
		t.Errorf("首期水电应从底数起算、用量 0：水 %v 电 %v 气 %v", bill.WaterFee, bill.ElecFee, bill.GasFee)
	}
	if bill.CalculationMode != calculationModeDailyActual {
		t.Errorf("首期计费方式 = %s, want daily_actual", bill.CalculationMode)
	}
	if bill.TenantName != "换房租户" || bill.Payable != 840 {
		t.Errorf("首期账单租户/应缴不对：%s / %v", bill.TenantName, bill.Payable)
	}

	// 重复换房必须被拒，不能二次结算。
	again := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/transfer", tenantID), map[string]interface{}{
		"new_room_id": roomB, "switch_date": "2026-11-10",
	})
	if again.Code == http.StatusOK {
		t.Fatalf("已退租租户不应再次换房：%s", again.Body.String())
	}
}

func TestTenantTransferAnchorDayCrossMonth(t *testing.T) {
	env := setupEnv(t)
	roomA := env.seedRoom("TB1", 1000, 100)
	roomB := env.seedRoom("TB2", 1200, 200)
	// 10 号入住 → 出账锚点自动取 10：旧房 11-10~11-20 是 11 天，新房 11-20~12-09 是 20 天。
	tenantID := transferTestTenant(t, env, roomA, map[string]interface{}{"move_in_date": "2026-10-10"})

	pw := env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/transfer/preview?switch_date=2026-11-20&new_room_id=%d", tenantID, roomB), nil)
	if pw.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", pw.Code, pw.Body.String())
	}
	pdata := field(t, decodeBody(t, pw), "data").(map[string]interface{})
	oldCycle := pdata["old_cycle"].(map[string]interface{})
	if num(oldCycle["days"]) != 11 || oldCycle["period"] != "2026-11" || oldCycle["end"] != "2026-12-09" {
		t.Errorf("旧房周期不对：%+v", oldCycle)
	}
	newCycle := pdata["new_cycle"].(map[string]interface{})
	if num(newCycle["days"]) != 20 || num(newCycle["rent_reference"]) != 800 {
		t.Errorf("新房 20 天租金参考 = %+v, want 800", newCycle)
	}

	cw := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/transfer", tenantID), map[string]interface{}{
		"new_room_id": roomB, "switch_date": "2026-11-20",
		"rent_fee":        366.67,
		"init_water":      10.0,
		"create_new_bill": true,
	})
	if cw.Code != http.StatusOK {
		t.Fatalf("transfer: %d %s", cw.Code, cw.Body.String())
	}
	cd := field(t, decodeBody(t, cw), "data").(map[string]interface{})
	newTenantID := uint(num(cd["new_tenant_id"]))
	var newTenant Tenant
	if err := env.db.First(&newTenant, newTenantID).Error; err != nil {
		t.Fatalf("load new tenant: %v", err)
	}
	if newTenant.BillingAnchorDay != 10 {
		t.Errorf("新房锚点应沿用旧租户 10，实得 %d", newTenant.BillingAnchorDay)
	}
	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", roomB, "2026-11").First(&bill).Error; err != nil {
		t.Fatalf("load new bill: %v", err)
	}
	if bill.CoverageStart != "2026-11-20" || bill.CoverageEnd != "2026-12-09" {
		t.Errorf("跨月覆盖区间 = %s ~ %s", bill.CoverageStart, bill.CoverageEnd)
	}
	if bill.Rent != 800 {
		t.Errorf("新房跨月首期租金 = %v, want 800", bill.Rent)
	}
}

func TestTenantTransferRejectsOccupiedRoomAndInvalidDate(t *testing.T) {
	env := setupEnv(t)
	roomA := env.seedRoom("TC1", 1000, 100)
	roomB := env.seedRoom("TC2", 1200, 200)
	tenantID := transferTestTenant(t, env, roomA, map[string]interface{}{"move_in_date": "2026-11-01"})
	env.seedTenant(roomB, "已住租户")

	pw := env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/transfer/preview?switch_date=2026-11-10&new_room_id=%d", tenantID, roomB), nil)
	if pw.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", pw.Code, pw.Body.String())
	}
	pdata := field(t, decodeBody(t, pw), "data").(map[string]interface{})
	newRoom := pdata["new_room"].(map[string]interface{})
	if newRoom["available"] != false {
		t.Errorf("有在租租户的房源应不可选：%+v", newRoom)
	}

	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/tenants/%d/transfer", tenantID), map[string]interface{}{
		"new_room_id": roomB, "switch_date": "2026-11-10",
	})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "还有在租租户") {
		t.Fatalf("换入已出租房应 400：%d %s", w.Code, w.Body.String())
	}
	if w := env.do(http.MethodGet, fmt.Sprintf("/api/rental/tenants/%d/transfer/preview?switch_date=2026-10-01", tenantID), nil); w.Code != http.StatusBadRequest {
		t.Errorf("换房日早于入住日应 400：%d %s", w.Code, w.Body.String())
	}
	var cnt int64
	env.db.Model(&CheckoutSettlement{}).Where("tenant_id = ?", tenantID).Count(&cnt)
	if cnt != 0 {
		t.Errorf("失败的换房不应留下结算单：%d", cnt)
	}
	var still Tenant
	env.db.First(&still, tenantID)
	if !still.Active || still.RoomID != roomA {
		t.Errorf("失败的换房不应改动原租户：%+v", still)
	}
	_ = time.Now()
}
