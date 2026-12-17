// export_completeness_test.go — 2026-12-16 其他列表导出补全：房源/账单/抄表新增列。
package rental

import (
	"net/http"
	"testing"
)

func exportRowMap(t *testing.T, records [][]string) map[string]string {
	t.Helper()
	if len(records) < 2 {
		t.Fatalf("导出行数不足: %v", records)
	}
	if len(records[0]) != len(records[1]) {
		t.Fatalf("表头/数据列数不一致 %d/%d", len(records[0]), len(records[1]))
	}
	m := make(map[string]string, len(records[0]))
	for i := range records[0] {
		m[records[0][i]] = records[1][i]
	}
	return m
}

func TestRoomExportIncludesListExtraFields(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger,
		Community: "导出小区", RoomNo: "R-FULL-1", Building: "1栋", Unit: "2单元", Floor: "3",
		Tags: []string{"精装", "临街"}, LandlordName: "王房东", LandlordPhone: "13900000001",
		ReferralMode: "percent", ReferralValue: 50,
		ElecTou: true, ElecPeakPrice: 1.2, ElecValleyPrice: 0.5,
		InitialElecPeak: 100, InitialElecValley: 20,
	}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("造房源: %v", err)
	}
	tenant := Tenant{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Name: "在租甲", Active: true}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatalf("造租户: %v", err)
	}
	photo := RoomPhoto{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, FileName: "a.jpg", MimeType: "image/jpeg"}
	if err := env.db.Create(&photo).Error; err != nil {
		t.Fatalf("造房源照片: %v", err)
	}

	w := env.do(http.MethodGet, "/api/rental/rooms/export?keyword=R-FULL-1", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("rooms export: %d %s", w.Code, w.Body.String())
	}
	records := parseBusinessConfigTestCSV(t, w.Body.String())
	if len(records[0]) != len(roomExportColumns) {
		t.Fatalf("房源导出列数 = %d, want %d", len(records[0]), len(roomExportColumns))
	}
	got := exportRowMap(t, records)
	want := map[string]string{
		"在租租户": "在租甲", "房源状态": "在租", "标签": "精装、临街",
		"房东姓名": "王房东", "房东联系电话": "13900000001",
		"介绍费方式": "月租金百分比", "介绍费金额": "50",
		"峰谷分时": "是", "峰时电价": "1.20", "谷时电价": "0.50",
		"房源照片数": "1",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if got["峰时电表底数"] == "" || got["谷时电表底数"] == "" {
		t.Errorf("峰谷表底缺失: %q/%q", got["峰时电表底数"], got["谷时电表底数"])
	}
}

func TestBillExportIncludesAllBillFields(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "B-FULL-1", 1000, 30, 20)
	if err := env.db.Model(&Room{}).Where("id = ?", room.ID).Update("community", "账单小区").Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&Tenant{}).Where("room_id = ?", room.ID).Update("lease_end_date", "2027-01-31").Error; err != nil {
		t.Fatal(err)
	}
	createBillFor(t, env, room.ID, "2026-12")
	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", room.ID, "2026-12").First(&bill).Error; err != nil {
		t.Fatalf("取账单: %v", err)
	}
	bill.WaterFee, bill.ElecFee, bill.GasFee = 12.5, 20, 5
	bill.DepositFee, bill.ExtraAmount = 100, 7
	bill.TotalAmount, bill.CarryIn, bill.Payable, bill.PaidAmount = 1200, 50, 1250, 500
	bill.Status = billStatusPartial
	bill.DepositItems = []DepositItem{{Name: "租房押金", Amount: 100}}
	bill.ExcludedFees = []string{"water"}
	bill.DisabledFees = []string{"gas"}
	bill.CycleBilling = true
	bill.ElecTou = true
	bill.ElecPeakLast, bill.ElecPeakNow = 100, 110
	bill.ElecValleyLast, bill.ElecValleyNow = 20, 25
	bill.ElecPeakPrice, bill.ElecValleyPrice = 1.2, 0.5
	bill.BillWaterAmount, bill.BillElecAmount, bill.BillGasAmount = 33, 44, 55
	bill.BillingAnchorDay = 15
	bill.ReceiptNo = "R-202612-001"
	bill.IssuerName = "开单人"
	if err := env.db.Save(&bill).Error; err != nil {
		t.Fatalf("改账单: %v", err)
	}

	w := env.do(http.MethodGet, "/api/rental/export?room_id="+itoa(room.ID)+"&period=2026-12", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("bills export: %d %s", w.Code, w.Body.String())
	}
	records := parseBusinessConfigTestCSV(t, w.Body.String())
	if len(records[0]) != len(billExportColumns) {
		t.Fatalf("账单导出列数 = %d, want %d", len(records[0]), len(billExportColumns))
	}
	got := exportRowMap(t, records)
	want := map[string]string{
		"小区": "账单小区", "到期时间": "2027-01-31",
		"水费": "12.50", "电费": "20.00", "燃气费": "5.00",
		"押金": "100.00", "押金明细": "租房押金:100.00", "其他收费": "7.00",
		"本期费用合计": "1200.00", "上期结转": "50.00", "本期应缴": "1250.00",
		"欠缴": "750.00", "状态": "部分已缴",
		"计费方式": "自动", "出账日锚点": "15", "整单按周期出账": "是",
		"峰谷分时": "是", "峰时电价": "1.20", "谷时电价": "0.50",
		"按金额计水费": "33.00", "按金额计电费": "44.00", "按金额计燃气费": "55.00",
		"不参与计费项目": "水费", "停用收费项目": "燃气费",
		"单据编号": "R-202612-001", "开单人": "开单人", "账单类型": "普通账单",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if got["覆盖起始日"] == "" || got["覆盖截止日"] == "" || got["开单时间"] == "" {
		t.Errorf("时间字段缺失: %v", got)
	}
}

func TestMeterExportIncludesLeaseEndAndAmountFields(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "M-FULL-1", 1000, 30, 20)
	if err := env.db.Model(&Tenant{}).Where("room_id = ?", room.ID).Update("lease_end_date", "2027-05-31").Error; err != nil {
		t.Fatal(err)
	}
	rec := seedMeterP1Record(t, env, env.personalLedger, room.ID, "2026-12", "2026-12-20", 10, 20, 30)
	if err := env.db.Model(&MeterRecord{}).Where("id = ?", rec.ID).Updates(map[string]interface{}{
		"bill_water_amount": 11.5, "bill_elec_amount": 22.0, "bill_gas_amount": 33.0, "auto_settled": true,
	}).Error; err != nil {
		t.Fatal(err)
	}
	records := exportMeterP1CSV(t, env, "period_from=2026-12&period_to=2026-12")
	got := exportRowMap(t, records)
	want := map[string]string{
		"到期时间": "2027-05-31", "是否自动生成": "是",
		"按金额计水费": "11.50", "按金额计电费": "22.00", "按金额计燃气费": "33.00",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if len(records[0]) != len(meterExportColumns) {
		t.Errorf("抄表导出列数 = %d, want %d", len(records[0]), len(meterExportColumns))
	}
}

