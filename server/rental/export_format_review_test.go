package rental

import (
	"net/http"

	"strings"

	"testing"

	"time"
)

func TestConfiguredExportFormattingAcrossModules(t *testing.T) {

	env := setupEnv(t)

	if err := seedBusinessConfigs(env.db); err != nil {

		t.Fatal(err)

	}

	if err := env.db.Model(&BusinessConfig{}).Where("`key` = ?", meterDisplayBusinessConfigKey).
		Update("value", `{"show_unit":true,"water_decimals":0,"electric_decimals":1,"gas_decimals":2,"amount_decimals":1}`).Error; err != nil {

		t.Fatal(err)

	}

	room := Room{

		UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "FMT-1", Community: "格式小区",

		DefaultRent: 1234.56, DefaultSanitationFee: 10.2, DefaultManagementFee: 5,

		InitialWater: 12.3, InitialElec: 45.6, InitialGas: 78.9, ElecPrice: 1.2, GasPrice: 3.5,
	}

	if err := env.db.Create(&room).Error; err != nil {

		t.Fatal(err)

	}

	tenant := Tenant{

		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Name: "格式租户", Active: true,

		Deposit: 1234.56, WaterMode: waterModeMeter, WaterPrice: 5.55, PayCycle: payCycleMonthly,
	}

	if err := env.db.Create(&tenant).Error; err != nil {

		t.Fatal(err)

	}

	bill := Bill{

		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, RoomNo: room.RoomNo, TenantName: tenant.Name,

		Period: "2026-11", Rent: 1234.56, WaterLast: 12.3, WaterNow: 13.4, ElecLast: 45.6, ElecNow: 46.7, GasLast: 78.9, GasNow: 89.01,

		WaterPrice: 5.55, ElecPrice: 1.2, GasPrice: 3.5, SanitationFee: 10.2, ManagementFee: 5, PaidAmount: 100,

		TotalAmount: 1234.56, Status: "partial",
	}

	if err := env.db.Create(&bill).Error; err != nil {

		t.Fatal(err)

	}

	if err := env.db.Create(&MeterRecord{UserID: env.adminID, LedgerID: env.personalLedger, RoomID: room.ID, Period: "2026-11", Water: 12.3, Elec: 45.6, Gas: 78.9}).Error; err != nil {

		t.Fatal(err)

	}

	if err := env.db.Create(&Payment{UserID: env.adminID, LedgerID: env.personalLedger, BillID: bill.ID, PaidAt: time.Date(2026, 11, 2, 12, 0, 0, 0, time.Local), Amount: 1234.56, Items: `[{"key":"rent","name":"租金","amount":1234.56}]`}).Error; err != nil {

		t.Fatal(err)

	}

	w := env.do(http.MethodGet, "/api/rental/meter-records/export", nil)

	if w.Code != http.StatusOK {

		t.Fatalf("meter export: %d %s", w.Code, w.Body.String())

	}

	meterRows := parseBusinessConfigTestCSV(t, w.Body.String())

	if len(meterRows) != 2 {

		t.Fatalf("meter export rows = %d, want 2", len(meterRows))

	}

	for index, want := range map[int]string{3: "12.3", 6: "45.6", 9: "78.90", 13: "1234.56"} {

		if meterRows[1][index] != want {

			t.Errorf("meter export column %d = %q, want %q", index, meterRows[1][index], want)

		}

	}

	w = env.do(http.MethodGet, "/api/rental/payments/export", nil)

	if w.Code != http.StatusOK {

		t.Fatalf("payment export: %d %s", w.Code, w.Body.String())

	}

	paymentRows := parseBusinessConfigTestCSV(t, w.Body.String())

	if len(paymentRows) != 2 || paymentRows[1][5] != "1234.56" || !strings.Contains(paymentRows[1][4], "1234.56") {

		t.Fatalf("payment export not precision-safe: %#v", paymentRows)

	}

	w = env.do(http.MethodGet, "/api/rental/tenants/export", nil)

	if w.Code != http.StatusOK {

		t.Fatalf("tenant export: %d %s", w.Code, w.Body.String())

	}

	tenantRows := parseBusinessConfigTestCSV(t, w.Body.String())

	if len(tenantRows) != 2 || tenantRows[1][7] != "1234.56" || tenantRows[1][9] != "5.55" {

		t.Fatalf("tenant export not precision-safe: %#v", tenantRows)

	}

}

func TestCSVExportRoundTripPreservesPrecision(t *testing.T) {

	env := setupEnv(t)

	if err := seedBusinessConfigs(env.db); err != nil {

		t.Fatal(err)

	}

	if err := env.db.Model(&BusinessConfig{}).Where("`key` = ?", meterDisplayBusinessConfigKey).
		Update("value", `{"show_unit":true,"water_decimals":0,"electric_decimals":0,"gas_decimals":0,"amount_decimals":0}`).Error; err != nil {

		t.Fatal(err)

	}

	w := env.do(http.MethodPost, "/api/rental/rooms", map[string]interface{}{

		"room_no": "PRECISION", "community": "精度小区", "default_rent": 1234.56, "area_size": 72.34,
	})

	if w.Code != http.StatusOK {

		t.Fatalf("create room: %d %s", w.Code, w.Body.String())

	}

	roomID := uint(field(t, decodeBody(t, w), "data", "id").(float64))

	if w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{

		"room_id": roomID, "name": "精度租户",
	}); w.Code != http.StatusOK {

		t.Fatalf("create tenant: %d %s", w.Code, w.Body.String())

	}

	if w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{

		"room_id": roomID, "period": "2026-11", "rent": 1234.56,
	}); w.Code != http.StatusOK {

		t.Fatalf("create bill: %d %s", w.Code, w.Body.String())

	}

	w = env.do(http.MethodGet, "/api/rental/rooms/export", nil)

	if w.Code != http.StatusOK {

		t.Fatalf("room export: %d %s", w.Code, w.Body.String())

	}

	roomRows := parseBusinessConfigTestCSV(t, w.Body.String())

	if len(roomRows) != 2 || roomRows[1][5] != "1234.56" || roomRows[1][21] != "72.34" {

		t.Fatalf("room export lost precision: %#v", roomRows)

	}

	w = importRoomsCSVBody(env, strings.TrimPrefix(w.Body.String(), "\ufeff"))

	if w.Code != http.StatusOK {

		t.Fatalf("room reimport: %d %s", w.Code, w.Body.String())

	}

	var room Room

	if err := env.db.First(&room, roomID).Error; err != nil {

		t.Fatal(err)

	}

	if room.DefaultRent != 1234.56 || room.AreaSize != 72.34 {

		t.Fatalf("room round trip lost precision: %#v", room)

	}

	w = env.do(http.MethodGet, "/api/rental/export", nil)

	if w.Code != http.StatusOK {

		t.Fatalf("bill export: %d %s", w.Code, w.Body.String())

	}

	billRows := parseBusinessConfigTestCSV(t, w.Body.String())

	if len(billRows) != 2 || billRows[1][3] != "1234.56" {

		t.Fatalf("bill export lost precision: %#v", billRows)

	}

	w = env.importCSVBody(strings.TrimPrefix(w.Body.String(), "\ufeff"))

	if w.Code != http.StatusOK {

		t.Fatalf("bill reimport: %d %s", w.Code, w.Body.String())

	}

	var bill Bill

	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-11").First(&bill).Error; err != nil {

		t.Fatal(err)

	}

	if bill.Rent != 1234.56 {

		t.Fatalf("bill round trip lost precision: %#v", bill)

	}

}
