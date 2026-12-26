package rental

// export_import_roundtrip_test.go — 2026-12-26 粉丝反馈：抄表记录导出后原封不动导回提示日期格式不对。
// 规则：系统导出的文件必须能直接导回对应的导入入口；这里用真实导出文件回导做回归。

import (
	"bytes"
	"net/http"
	"testing"
)

func TestMeterRecordExportImportRoundTrip(t *testing.T) {
	env := setupEnv(t)
	// 同一房号出现在不同小区/楼栋：只带房号的导出回导会报「匹配到多套房源」。
	roomA := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{
		Community: "阳光小区", Building: "1栋", Unit: "1单元", RoomNo: "RT101",
	})
	roomB := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{
		Community: "翡翠湾", Building: "2栋", Unit: "2单元", RoomNo: "RT101",
	})
	// 燃气表关闭：导出的燃气列应为空，不能写 0 导致回导报「未启用燃气表」。
	if err := setLedgerConfigValue(env.db, meterGasEnabledKey, "false", env.personalLedger); err != nil {
		t.Fatal(err)
	}
	seedMeterP1Record(t, env, env.personalLedger, roomA.ID, "2026-12", "2026-12-26", 12.5, 88.8, 3)
	seedMeterP1Record(t, env, env.personalLedger, roomB.ID, "2026-12", "2026-12-26", 20, 100, 0)

	w := env.do(http.MethodGet, "/api/rental/meter-records/export?format=xlsx&ledger_id="+itoa(env.personalLedger), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("meter export: %d %s", w.Code, w.Body.String())
	}
	body := w.Body.Bytes()
	records, err := readXLSXRecords(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("parse exported xlsx: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("export rows = %d, want header + 2", len(records))
	}
	header := records[0]
	col := map[string]int{}
	for i, h := range header {
		col[h] = i
	}
	for _, want := range []string{"房源ID", "小区", "楼栋", "单元"} {
		if _, ok := col[want]; !ok {
			t.Fatalf("export header missing %s: %v", want, header)
		}
	}
	if gas := records[1][col["燃气读数"]]; gas != "" {
		t.Fatalf("disabled gas export = %q, want empty", gas)
	}
	if records[1][col["房源ID"]] == "" || records[1][col["小区"]] == "" {
		t.Fatalf("room locator columns empty: %v", records[1])
	}

	pw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/preview", "2026-12", "抄表记录.xlsx", body)
	preview := meterRecordImportPreviewData(t, pw)
	summary := preview["summary"].(map[string]interface{})
	if num(summary["total"]) != 2 || num(summary["valid"]) != 2 || num(summary["invalid"]) != 0 {
		t.Fatalf("roundtrip preview = %#v rows=%v", summary, preview["rows"])
	}
	cw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "抄表记录.xlsx", body)
	result := meterRecordImportCommitData(t, cw)
	if num(result["updated"]) != 2 || len(result["failed"].([]interface{})) != 0 {
		t.Fatalf("roundtrip commit = %#v", result)
	}
	var recA MeterRecord
	if err := env.db.Where("room_id = ? AND period = ? AND org_id = ?", roomA.ID, "2026-12", env.personalLedger).First(&recA).Error; err != nil {
		t.Fatal(err)
	}
	if recA.Water != 12.5 || recA.Elec != 88.8 || recA.ReadAt != "2026-12-26" {
		t.Fatalf("roundtrip record A = %#v", recA)
	}
}

func TestMeterRecordImportAcceptsWPSDateFormats(t *testing.T) {
	env := setupEnv(t)
	seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "WPS01", Community: "日期小区"})
	seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "WPS02", Community: "日期小区"})
	raw := meterRecordImportTestCSV([][]string{
		{"小区", "房号", "账期", "水表读数", "电表读数", "抄表时间"},
		{"日期小区", "WPS01", "2026年12月", "12.5", "88.8", "2026/12/26 0:00:00"},
		{"日期小区", "WPS02", "2026-12-01 00:00:00", "13.5", "89.8", "2026年12月26日"},
	})
	w := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/preview", "2026-12", "WPS日期.csv", raw)
	preview := meterRecordImportPreviewData(t, w)
	summary := preview["summary"].(map[string]interface{})
	if num(summary["total"]) != 2 || num(summary["valid"]) != 2 || num(summary["invalid"]) != 0 {
		t.Fatalf("WPS date preview = %#v rows=%v", summary, preview["rows"])
	}
	for _, item := range preview["rows"].([]interface{}) {
		row := item.(map[string]interface{})
		if row["period"] != "2026-12" || row["read_at"] != "2026-12-26" {
			t.Errorf("row period/read_at = %v/%v, want 2026-12/2026-12-26", row["period"], row["read_at"])
		}
	}
}

func TestAllExportsImportRoundTrip(t *testing.T) {
	env := setupEnv(t)
	room := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{
		Community: "回导小区", Building: "1栋", Unit: "2单元", Floor: "3",
		RoomNo: "RT-ALL-1", DefaultRent: 1500, DefaultSanitationFee: 10, DefaultManagementFee: 30,
		ElecPrice: 1.2, GasPrice: 3.5, InitialWater: 100, InitialElec: 800, InitialGas: 50,
		HouseType: roomHouseTypeEstate, Notes: "房源回导",
	})
	tenant := Tenant{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID,
		Name: "回导租户", Phone: "13800000000", IDCard: "110101199001011234",
		Active: true, PayCycle: payCycleMonthly, BillingAnchorDay: 1,
		MoveInDate: "2026-01-01", LeaseEndDate: "2027-01-31", Deposit: 2000,
	}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	createBillFor(t, env, room.ID, "2026-12")
	// 开票会自动沉淀一条抄表台账，直接改这条记录，避免人为造出同房同账期重复行。
	if err := env.db.Model(&MeterRecord{}).
		Where("room_id = ? AND period = ? AND org_id = ?", room.ID, "2026-12", env.personalLedger).
		Updates(map[string]interface{}{"water": 110, "elec": 850, "gas": 55, "read_at": "2026-12-26", "auto_settled": false}).Error; err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		exportURL string
		importURL string
	}{
		{"rooms", "/api/rental/rooms/export?format=xlsx&ledger_id=" + itoa(env.personalLedger), "/api/rental/rooms/import/preview"},
		{"tenants", "/api/rental/tenants/export?format=xlsx&ledger_id=" + itoa(env.personalLedger), "/api/rental/tenants/import/preview"},
		{"bills", "/api/rental/export?format=xlsx&ledger_id=" + itoa(env.personalLedger), "/api/rental/import/preview"},
		{"meters", "/api/rental/meter-records/export?format=xlsx&ledger_id=" + itoa(env.personalLedger), "/api/rental/meter-records/import/preview"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := env.do(http.MethodGet, tc.exportURL, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("export: %d %s", w.Code, w.Body.String())
			}
			raw := w.Body.Bytes()
			if !bytes.HasPrefix(raw, []byte{'P', 'K', 0x03, 0x04}) {
				t.Fatalf("export is not xlsx: %q", raw[:minInt(len(raw), 20)])
			}
			period := ""
			if tc.name == "meters" {
				period = "2026-12"
			}
			pw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
				tc.importURL, period, tc.name+".xlsx", raw)
			if pw.Code != http.StatusOK {
				t.Fatalf("import preview: %d %s", pw.Code, pw.Body.String())
			}
			data := field(t, decodeBody(t, pw), "data").(map[string]interface{})
			summary := data["summary"].(map[string]interface{})
			if tc.name == "meters" {
				if num(summary["valid"]) != 1 || num(summary["invalid"]) != 0 {
					t.Fatalf("meter roundtrip summary = %#v rows=%v", summary, data["rows"])
				}
			} else if num(summary["error"]) != 0 {
				t.Fatalf("%s roundtrip summary = %#v rows=%v", tc.name, summary, data["rows"])
			}
		})
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
