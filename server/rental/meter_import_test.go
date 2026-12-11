package rental

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func meterImportTestCSV(room Room, period string, waterNow, elecNow, gasNow float64) []byte {
	return meterImportTestCSVFull(room, period, 0, waterNow, 0, elecNow, 0, gasNow)
}

func meterImportTestCSVFull(room Room, period string, waterLast, waterNow, elecLast, elecNow, gasLast, gasNow float64) []byte {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(meterImportColumns)
	_ = w.Write([]string{
		strconv.FormatUint(uint64(room.ID), 10), room.Community, room.Building, room.Unit, room.RoomNo,
		"逐单客", period, fmt.Sprintf("%g", waterLast), fmt.Sprintf("%g", waterNow), fmt.Sprintf("%g", elecLast), fmt.Sprintf("%g", elecNow), fmt.Sprintf("%g", gasLast), fmt.Sprintf("%g", gasNow), "", "", "", "CSV测试",
	})
	w.Flush()
	return buf.Bytes()
}

func doMeterImportMultipart(env *testEnv, path, period string, raw []byte) *httptest.ResponseRecorder {
	return doMeterImportMultipartAs(env, env.token, env.personalLedger, path, period, raw)
}

func doMeterImportMultipartAs(env *testEnv, token string, ledgerID uint, path, period string, raw []byte) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", "meter-import.csv")
	if err != nil {
		env.t.Fatal(err)
	}
	if _, err := part.Write(raw); err != nil {
		env.t.Fatal(err)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("%s?period=%s&ledger_id=%d", path, period, ledgerID), &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	env.r.ServeHTTP(w, req)
	return w
}

func TestMeterImportTemplatePreviewAndCommit(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "CSV01", 1000, 20, 30)
	settings := defaultReceiptSettings()
	settings.Fields["tenant"] = false
	settingsJSON, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&Tenant{}).Where("room_id = ?", room.ID).
		Updates(map[string]interface{}{"rent_override": 800, "receipt_settings": string(settingsJSON)}).Error; err != nil {
		t.Fatal(err)
	}
	fee := TenantFeeItem{UserID: env.adminID, LedgerID: room.LedgerID, TenantID: 0, FeeKey: "csv_network", Name: "网络费", Amount: 50, Cycle: payCycleMonthly, Enabled: true, Sort: 1}
	var tenant Tenant
	if err := env.db.Where("room_id = ?", room.ID).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	fee.TenantID = tenant.ID
	if err := env.db.Create(&fee).Error; err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/rental/meter-import/template?period=2027-03&ledger_id=%d", env.personalLedger), nil)
	req.Header.Set("Authorization", "Bearer "+env.token)
	tw := httptest.NewRecorder()
	env.r.ServeHTTP(tw, req)
	if tw.Code != http.StatusOK || !strings.Contains(tw.Body.String(), room.RoomNo) || !strings.Contains(tw.Body.String(), "2027-03") {
		t.Fatalf("template = %d %s", tw.Code, tw.Body.String())
	}

	raw := meterImportTestCSV(*room, "2027-03", 110, 220, 40)
	pw := doMeterImportMultipart(env, "/api/rental/meter-import/preview", "2027-03", raw)
	if pw.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", pw.Code, pw.Body.String())
	}
	preview := field(t, decodeBody(t, pw), "data").(map[string]interface{})
	summary := preview["summary"].(map[string]interface{})
	if num(summary["valid"]) != 1 || num(summary["invalid"]) != 0 {
		t.Fatalf("preview summary = %#v", summary)
	}
	rows := preview["rows"].([]interface{})
	if errs, ok := rows[0].(map[string]interface{})["errors"].([]interface{}); !ok || len(errs) != 0 {
		t.Fatalf("合法行 errors 应为空数组，实得 %#v", rows[0].(map[string]interface{})["errors"])
	}

	cw := doMeterImportMultipart(env, "/api/rental/meter-import/commit", "2027-03", raw)
	if cw.Code != http.StatusOK {
		t.Fatalf("commit = %d %s", cw.Code, cw.Body.String())
	}
	result := field(t, decodeBody(t, cw), "data").(map[string]interface{})
	if num(result["created"]) != 1 || num(result["total"]) <= 0 {
		t.Fatalf("commit result = %#v", result)
	}
	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", room.ID, "2027-03").First(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if bill.Rent != 800 || bill.TenantID != tenant.ID || bill.PaidAmount != 0 || bill.Status != billStatusUnpaid {
		t.Fatalf("bill = %#v", bill)
	}
	if bill.ReceiptSettings == nil || bill.ReceiptSettings.Fields["tenant"] {
		t.Fatalf("receipt snapshot = %#v", bill.ReceiptSettings)
	}
	var items []BillItem
	if err := env.db.Where("bill_id = ?", bill.ID).Find(&items).Error; err != nil {
		t.Fatal(err)
	}
	if !hasBillItemKey(items, "csv_network") {
		t.Fatalf("special fee missing: %#v", items)
	}
	var meter MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", room.ID, "2027-03").First(&meter).Error; err != nil {
		t.Fatal(err)
	}
	if meter.Water != 110 || meter.Elec != 220 || meter.Gas != 40 || !strings.Contains(meter.Note, meterImportNoteMarker) {
		t.Fatalf("meter = %#v", meter)
	}
}

func TestMeterImportRejectsBackwardReadingAtomically(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "CSV02", 1000, 20, 30)
	if err := env.db.Model(room).Update("initial_water", 100).Error; err != nil {
		t.Fatal(err)
	}
	raw := meterImportTestCSVFull(*room, "2027-04", 100, 90, 0, 220, 0, 40)
	pw := doMeterImportMultipart(env, "/api/rental/meter-import/preview", "2027-04", raw)
	if pw.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", pw.Code, pw.Body.String())
	}
	preview := field(t, decodeBody(t, pw), "data").(map[string]interface{})
	if num(preview["summary"].(map[string]interface{})["invalid"]) != 1 {
		t.Fatalf("preview = %#v", preview)
	}
	cw := doMeterImportMultipart(env, "/api/rental/meter-import/commit", "2027-04", raw)
	if cw.Code != http.StatusBadRequest {
		t.Fatalf("commit = %d %s", cw.Code, cw.Body.String())
	}
	var count int64
	env.db.Model(&Bill{}).Where("room_id = ? AND period = ?", room.ID, "2027-04").Count(&count)
	if count != 0 {
		t.Fatalf("invalid import created %d bills", count)
	}
}

func TestMeterImportRejectsDuplicateBillAndEmptyFile(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "CSV03", 1000, 20, 30)
	if _, err := newBillFromRoomChecked(env.db, room, "2027-05"); err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&Bill{UserID: env.adminID, LedgerID: room.LedgerID, RoomID: room.ID, Period: "2027-05", RoomNo: room.RoomNo, TotalAmount: 1000, Payable: 1000, Status: billStatusUnpaid}).Error; err != nil {
		t.Fatal(err)
	}
	raw := meterImportTestCSV(*room, "2027-05", 110, 220, 40)
	pw := doMeterImportMultipart(env, "/api/rental/meter-import/preview", "2027-05", raw)
	if pw.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", pw.Code, pw.Body.String())
	}
	preview := field(t, decodeBody(t, pw), "data").(map[string]interface{})
	if num(preview["summary"].(map[string]interface{})["invalid"]) != 1 {
		t.Fatalf("preview = %#v", preview)
	}
	ew := doMeterImportMultipart(env, "/api/rental/meter-import/preview", "2027-05", nil)
	if ew.Code != http.StatusBadRequest {
		t.Fatalf("empty preview = %d %s", ew.Code, ew.Body.String())
	}
}

func hasBillItemKey(items []BillItem, key string) bool {
	for _, item := range items {
		if item.FeeKey == key {
			return true
		}
	}
	return false
}

func TestMeterImportActualAmountsWithoutReadings(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "CSV04", 1000, 20, 30)
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(meterImportColumns)
	_ = w.Write([]string{
		strconv.FormatUint(uint64(room.ID), 10), room.Community, room.Building, room.Unit, room.RoomNo,
		"逐单客", "2027-06", "0", "", "0", "", "0", "", "88", "66", "0", "金额导入",
	})
	w.Flush()
	raw := buf.Bytes()
	pw := doMeterImportMultipart(env, "/api/rental/meter-import/preview", "2027-06", raw)
	if pw.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", pw.Code, pw.Body.String())
	}
	preview := field(t, decodeBody(t, pw), "data").(map[string]interface{})
	if num(preview["summary"].(map[string]interface{})["valid"]) != 1 {
		t.Fatalf("preview = %#v", preview)
	}
	cw := doMeterImportMultipart(env, "/api/rental/meter-import/commit", "2027-06", raw)
	if cw.Code != http.StatusOK {
		t.Fatalf("commit = %d %s", cw.Code, cw.Body.String())
	}
	var bill Bill
	if err := env.db.Where("room_id = ? AND period = ?", room.ID, "2027-06").First(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if bill.BillWaterAmount != 88 || bill.BillElecAmount != 66 || bill.WaterFee != 88 || bill.ElecFee != 66 {
		t.Fatalf("bill amounts = %#v", bill)
	}
}

func TestMeterImportCSVFormulaEscape(t *testing.T) {
	if got := escapeMeterImportCSVCell("=1+1"); got != "'=1+1" {
		t.Fatalf("escape = %q", got)
	}
	if got := csvUnescapeMeterImportCell("'=1+1"); got != "=1+1" {
		t.Fatalf("unescape = %q", got)
	}
}

func TestMeterImportRequiresMeterEditPermission(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "csv-owner")
	shared := createSharedLedger(t, env, owner.token, "CSV权限台账")
	w := doJSON(env.r, http.MethodPost, "/api/auth/register", "", map[string]interface{}{"username": "csv-viewer", "password": "secret123"})
	if w.Code != http.StatusOK {
		t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	viewerID := uint(field(t, decodeBody(t, w), "data", "user", "id").(float64))
	viewerToken := field(t, decodeBody(t, w), "data", "token").(string)
	inviteAndAccept(t, env, owner.token, viewerToken, shared, "csv-viewer")
	if w := doJSON(env.r, http.MethodPut, "/api/rental/ledgers/"+itoa(shared)+"/members/"+itoa(viewerID), owner.token,
		map[string]interface{}{"perms": map[string]string{ModuleBills: PermFull, ModuleMeters: PermView}}); w.Code != http.StatusOK {
		t.Fatalf("grant: %d %s", w.Code, w.Body.String())
	}
	for _, endpoint := range []string{"/api/rental/meter-import/preview", "/api/rental/meter-import/commit"} {
		w := doMeterImportMultipartAs(env, viewerToken, shared, endpoint, "2027-07", []byte("x"))
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s = %d, want 403", endpoint, w.Code)
		}
	}
}

func TestMeterImportRejectsTOUWithoutAmountAndMalformedCSV(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "CSV05", 1000, 20, 30)
	if err := env.db.Model(room).Update("elec_tou", true).Error; err != nil {
		t.Fatal(err)
	}
	raw := meterImportTestCSV(*room, "2027-08", 110, 220, 40)
	pw := doMeterImportMultipart(env, "/api/rental/meter-import/preview", "2027-08", raw)
	if pw.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", pw.Code, pw.Body.String())
	}
	preview := field(t, decodeBody(t, pw), "data").(map[string]interface{})
	if num(preview["summary"].(map[string]interface{})["invalid"]) != 1 {
		t.Fatalf("TOU preview = %#v", preview)
	}
	bad := append([]byte(strings.Join(meterImportColumns, ",")+"\n"), []byte("\"unclosed")...)
	if w := doMeterImportMultipart(env, "/api/rental/meter-import/preview", "2027-08", bad); w.Code != http.StatusBadRequest {
		t.Fatalf("malformed csv = %d %s", w.Code, w.Body.String())
	}
}
