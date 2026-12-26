package rental

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"smallgo/server/database"

	"github.com/gin-gonic/gin"
)

func meterRecordImportTestCSV(rows [][]string) []byte {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	for _, row := range rows {
		_ = w.Write(row)
	}
	w.Flush()
	return buf.Bytes()
}

func meterRecordImportTestXLSX(t *testing.T, rows [][]string) []byte {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	writeXLSX(c, "读数.xlsx", rows)
	if recorder.Code != http.StatusOK {
		t.Fatalf("write xlsx = %d %s", recorder.Code, recorder.Body.String())
	}
	return recorder.Body.Bytes()
}

func doMeterRecordImportMultipart(env *testEnv, token string, ledgerID uint, path, period, filename string, raw []byte) *httptest.ResponseRecorder {
	env.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		env.t.Fatal(err)
	}
	if _, err := part.Write(raw); err != nil {
		env.t.Fatal(err)
	}
	_ = mw.Close()
	query := url.Values{}
	if period != "" {
		query.Set("period", period)
	}
	if ledgerID > 0 {
		query.Set("ledger_id", strconv.FormatUint(uint64(ledgerID), 10))
	}
	target := path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req := httptest.NewRequest(http.MethodPost, target, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	env.r.ServeHTTP(w, req)
	return w
}

func seedMeterRecordImportRoom(t *testing.T, env *testEnv, userID, ledgerID uint, room Room) Room {
	t.Helper()
	room.UserID = userID
	room.LedgerID = ledgerID
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatalf("seed import room: %v", err)
	}
	return room
}

func meterRecordImportPreviewData(t *testing.T, w *httptest.ResponseRecorder) map[string]interface{} {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", w.Code, w.Body.String())
	}
	return field(t, decodeBody(t, w), "data").(map[string]interface{})
}

func meterRecordImportCommitData(t *testing.T, w *httptest.ResponseRecorder) map[string]interface{} {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("commit = %d %s", w.Code, w.Body.String())
	}
	return field(t, decodeBody(t, w), "data").(map[string]interface{})
}

func meterRecordImportRowErrors(t *testing.T, row interface{}) string {
	t.Helper()
	m, ok := row.(map[string]interface{})
	if !ok {
		t.Fatalf("row not object: %#v", row)
	}
	list, _ := m["errors"].([]interface{})
	parts := make([]string, 0, len(list))
	for _, item := range list {
		parts = append(parts, fmt.Sprint(item))
	}
	return strings.Join(parts, "；")
}

func TestMeterRecordImportTemplateXLSX(t *testing.T) {
	env := setupEnv(t)
	room := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{
		RoomNo: "TPL2", Community: "二期", Building: "2栋", Unit: "2单元",
	})
	req := httptest.NewRequest(http.MethodGet,
		"/api/rental/meter-records/import/template?period=2026-12&ledger_id="+itoa(env.personalLedger), nil)
	req.Header.Set("Authorization", "Bearer "+env.token)
	w := httptest.NewRecorder()
	env.r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("template = %d %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "spreadsheetml") {
		t.Fatalf("template content-type = %q", ct)
	}
	records, err := readXLSXRecords(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("read template xlsx: %v", err)
	}
	if len(records) < 2 {
		t.Fatalf("template rows = %d", len(records))
	}
	if strings.Join(records[0], "|") != strings.Join(meterRecordImportColumns, "|") {
		t.Fatalf("template header = %#v", records[0])
	}
	found := false
	for _, row := range records[1:] {
		if len(row) >= 6 && row[0] == itoa(room.ID) && row[1] == "二期" && row[4] == "TPL2" && row[5] == "2026-12" {
			found = true
			for _, idx := range []int{6, 7, 8, 9, 10} {
				if idx < len(row) && row[idx] != "" {
					t.Fatalf("template reading cell %d should be blank: %#v", idx, row)
				}
			}
		}
	}
	if !found {
		t.Fatalf("template missing seeded room: %#v", records)
	}
}

func TestMeterRecordImportFlexibleHeaderPartialUpdateAndPreserve(t *testing.T) {
	env := setupEnv(t)
	roomA := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{
		RoomNo: "MR-A1", Community: "一期", Building: "1栋", Unit: "1单元",
	})
	roomB := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{
		RoomNo: "MR-B2", Community: "二期", Building: "2栋", Unit: "2单元",
	})
	existing := MeterRecord{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomA.ID, Period: "2026-11",
		ReadAt: "2026-11-20", Water: 100, Elec: 200, Gas: 30, Note: "旧备注", AutoSettled: true,
		BillWaterAmount: 88, BillElecAmount: 66, BillGasAmount: 44,
	}
	if err := env.db.Create(&existing).Error; err != nil {
		t.Fatal(err)
	}
	bill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomA.ID, RoomNo: roomA.RoomNo,
		Period: "2026-11", Rent: 500, TotalAmount: 500, Payable: 500, Status: billStatusUnpaid,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}

	raw := meterRecordImportTestCSV([][]string{
		{"2026 年现场抄表清单"},
		{"抄表日期", "备注", "电表(度)", "房间号", "多余列"},
		{"2026/12/3", "", "1,234.5度", "MR-A1", "忽略我"},
		{"", "", "88", "MR-B2", "忽略我"},
	})
	path := "/api/rental/meter-records/import/preview"
	pw := doMeterRecordImportMultipart(env, env.token, env.personalLedger, path, "2026-11", "现场读数.csv", raw)
	preview := meterRecordImportPreviewData(t, pw)
	summary := preview["summary"].(map[string]interface{})
	if num(summary["total"]) != 2 || num(summary["valid"]) != 2 || num(summary["invalid"]) != 0 ||
		num(summary["new"]) != 1 || num(summary["update"]) != 1 {
		t.Fatalf("preview summary = %#v", summary)
	}
	detected, _ := preview["detected"].([]interface{})
	foundDetected := false
	for _, item := range detected {
		m := item.(map[string]interface{})
		if m["field"] == "电表读数" && m["header"] == "电表(度)" {
			foundDetected = true
		}
	}
	if !foundDetected {
		t.Fatalf("detected headers = %#v", detected)
	}

	cw := doMeterRecordImportMultipart(env, env.token, env.personalLedger, "/api/rental/meter-records/import/commit", "2026-11", "现场读数.csv", raw)
	result := meterRecordImportCommitData(t, cw)
	if num(result["created"]) != 1 || num(result["updated"]) != 1 || num(result["total"]) != 2 {
		t.Fatalf("commit result = %#v", result)
	}
	if failed, _ := result["failed"].([]interface{}); len(failed) != 0 {
		t.Fatalf("failed = %#v", failed)
	}

	var recA MeterRecord
	if err := env.db.First(&recA, existing.ID).Error; err != nil {
		t.Fatal(err)
	}
	if recA.Water != 100 || recA.Elec != 1234.5 || recA.Gas != 30 || recA.ReadAt != "2026-12-03" ||
		recA.Note != "旧备注" || recA.AutoSettled || recA.BillWaterAmount != 88 ||
		recA.BillElecAmount != 66 || recA.BillGasAmount != 44 {
		t.Fatalf("updated existing record = %#v", recA)
	}
	var recB MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomB.ID, "2026-11").First(&recB).Error; err != nil {
		t.Fatalf("new record: %v", err)
	}
	if recB.Water != 0 || recB.Elec != 88 || recB.Gas != 0 || recB.ReadAt != time.Now().Format("2006-01-02") || recB.Note != "" {
		t.Fatalf("new record = %#v", recB)
	}
	var billAfter Bill
	if err := env.db.First(&billAfter, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if billAfter.TotalAmount != 500 || billAfter.Payable != 500 {
		t.Fatalf("bill must not be changed: %#v", billAfter)
	}
}

func TestMeterRecordImportPartialRowsErrorsAndZeroReading(t *testing.T) {
	env := setupEnv(t)
	seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "ERR1"})
	seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "ERR2"})
	raw := meterRecordImportTestCSV([][]string{
		{"房号", "账期", "水表读数", "电表读数", "燃气表读数", "抄表时间", "备注"},
		{"ERR1", "2026-12", "12", "", "", "", ""},
		{"NOPE", "", "", "99", "", "", ""},
		{"ERR2", "", "", "-5", "", "", ""},
		{"ERR1", "2026-12", "", "8", "", "", ""},
		{"ERR2", "", "", "", "", "", ""},
		{"ERR2", "", "", "5", "", "2026-13-40", ""},
		{"ERR2", "", "", "", "0", "", ""},
	})
	pw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/preview", "2026-12", "部分错误.csv", raw)
	preview := meterRecordImportPreviewData(t, pw)
	summary := preview["summary"].(map[string]interface{})
	if num(summary["total"]) != 6 || num(summary["valid"]) != 2 || num(summary["invalid"]) != 4 || num(summary["new"]) != 2 {
		t.Fatalf("preview summary = %#v (blank row should be skipped)", summary)
	}
	rows := preview["rows"].([]interface{})
	allErrors := ""
	for _, row := range rows {
		allErrors += meterRecordImportRowErrors(t, row) + "|"
	}
	for _, want := range []string{"房源不存在", "不能为负数", "与第 2 行重复", "抄表时间格式"} {
		if !strings.Contains(allErrors, want) {
			t.Fatalf("preview errors missing %q: %s", want, allErrors)
		}
	}

	cw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "部分错误.csv", raw)
	result := meterRecordImportCommitData(t, cw)
	if num(result["created"]) != 2 || num(result["updated"]) != 0 || num(result["total"]) != 6 {
		t.Fatalf("commit result = %#v", result)
	}
	failed, _ := result["failed"].([]interface{})
	if len(failed) != 4 {
		t.Fatalf("failed rows = %d %#v", len(failed), failed)
	}
	failedText := ""
	for _, item := range failed {
		f := item.(map[string]interface{})
		failedText += fmt.Sprintf("%v:%v|", f["line"], f["reason"])
	}
	if !strings.Contains(failedText, "房源不存在") || !strings.Contains(failedText, "不能为负数") ||
		!strings.Contains(failedText, "重复") || !strings.Contains(failedText, "抄表时间格式") {
		t.Fatalf("failed reasons = %s", failedText)
	}

	var rec1 MeterRecord
	if err := env.db.Where("period = ? AND room_id IN (SELECT id FROM rooms WHERE room_no = ?)", "2026-12", "ERR1").First(&rec1).Error; err != nil {
		t.Fatal(err)
	}
	if rec1.Water != 12 || rec1.Elec != 0 || rec1.Gas != 0 {
		t.Fatalf("ERR1 record = %#v", rec1)
	}
	var rec2 MeterRecord
	if err := env.db.Where("period = ? AND room_id IN (SELECT id FROM rooms WHERE room_no = ?)", "2026-12", "ERR2").First(&rec2).Error; err != nil {
		t.Fatal(err)
	}
	if rec2.Water != 0 || rec2.Elec != 0 || rec2.Gas != 0 {
		t.Fatalf("ERR2 record must accept explicit zero gas: %#v", rec2)
	}
	var count int64
	env.db.Model(&MeterRecord{}).Where("period = ?", "2026-12").Count(&count)
	if count != 2 {
		t.Fatalf("meter record count = %d, want 2", count)
	}

	// 全部行都有错时提交返回 400，不写入。
	bad := meterRecordImportTestCSV([][]string{
		{"房号", "电表"},
		{"NOPE", "1"},
	})
	if w := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "全错.csv", bad); w.Code != http.StatusBadRequest {
		t.Fatalf("all-invalid commit = %d %s", w.Code, w.Body.String())
	}
}

func TestMeterRecordImportAmbiguousRoomLocationAndID(t *testing.T) {
	env := setupEnv(t)
	roomA := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{
		RoomNo: "DUP1", Community: "A区", Building: "1栋",
	})
	roomB := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{
		RoomNo: "DUP1", Community: "B区", Building: "2栋",
	})
	raw := meterRecordImportTestCSV([][]string{
		{"房源ID", "小区", "楼栋", "单元", "房号", "账期", "电表读数"},
		{"", "", "", "", "DUP1", "2026-12", "10"},
		{"", "A区", "", "", "DUP1", "2026-12", "20"},
		{"", "B区", "2栋", "", "DUP1", "2026-12", "30"},
		{itoa(roomB.ID), "A区", "", "", "DUP1", "2026-12", "40"},
		{itoa(roomA.ID), "A区", "1栋", "", "WRONG", "2026-12", "50"},
	})
	pw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/preview", "2026-12", "重名房源.csv", raw)
	preview := meterRecordImportPreviewData(t, pw)
	summary := preview["summary"].(map[string]interface{})
	if num(summary["total"]) != 5 || num(summary["valid"]) != 2 || num(summary["invalid"]) != 3 {
		t.Fatalf("preview summary = %#v", summary)
	}
	allErrors := ""
	for _, row := range preview["rows"].([]interface{}) {
		allErrors += meterRecordImportRowErrors(t, row) + "|"
	}
	for _, want := range []string{"匹配到多套房源", "房源ID 与填写", "不一致"} {
		if !strings.Contains(allErrors, want) {
			t.Fatalf("errors missing %q: %s", want, allErrors)
		}
	}
	cw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "重名房源.csv", raw)
	result := meterRecordImportCommitData(t, cw)
	if num(result["created"]) != 2 || num(result["updated"]) != 0 {
		t.Fatalf("commit result = %#v", result)
	}
	var recA, recB MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomA.ID, "2026-12").First(&recA).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Where("room_id = ? AND period = ?", roomB.ID, "2026-12").First(&recB).Error; err != nil {
		t.Fatal(err)
	}
	if recA.Elec != 20 || recB.Elec != 30 {
		t.Fatalf("rooms resolved wrongly: A=%v B=%v", recA.Elec, recB.Elec)
	}
}

func TestMeterRecordImportXLSX(t *testing.T) {
	env := setupEnv(t)
	roomID := env.seedRoom("XLSXMR", 1000, 0)
	raw := meterRecordImportTestXLSX(t, [][]string{
		{"电表", "房号", "抄表日期", "不明列"},
		{"321.5度", "XLSXMR", "2026/12/5", "忽略"},
	})
	pw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/preview", "2026-12", "现场读数.xlsx", raw)
	preview := meterRecordImportPreviewData(t, pw)
	summary := preview["summary"].(map[string]interface{})
	if num(summary["total"]) != 1 || num(summary["valid"]) != 1 || num(summary["invalid"]) != 0 {
		t.Fatalf("xlsx preview = %#v", summary)
	}
	cw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "现场读数.xlsx", raw)
	result := meterRecordImportCommitData(t, cw)
	if num(result["created"]) != 1 {
		t.Fatalf("xlsx commit = %#v", result)
	}
	var rec MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", roomID, "2026-12").First(&rec).Error; err != nil {
		t.Fatal(err)
	}
	if rec.Elec != 321.5 || rec.Water != 0 || rec.Gas != 0 || rec.ReadAt != "2026-12-05" {
		t.Fatalf("xlsx record = %#v", rec)
	}
}

func TestMeterRecordImportDisabledMeterHeaderAndFileErrors(t *testing.T) {
	env := setupEnv(t)
	seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "H1"})
	if err := setLedgerConfigValue(env.db, meterGasEnabledKey, "false", env.personalLedger); err != nil {
		t.Fatal(err)
	}
	raw := meterRecordImportTestCSV([][]string{
		{"房号", "水表读数", "燃气表"},
		{"H1", "10", "5"},
		{"H1", "12", ""},
	})
	pw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/preview", "2026-12", "禁用表.csv", raw)
	preview := meterRecordImportPreviewData(t, pw)
	summary := preview["summary"].(map[string]interface{})
	if num(summary["total"]) != 2 || num(summary["valid"]) != 1 || num(summary["invalid"]) != 1 {
		t.Fatalf("disabled gas preview = %#v", summary)
	}
	if !strings.Contains(preview["rows"].([]interface{})[0].(map[string]interface{})["errors"].([]interface{})[0].(string), "未启用燃气表") {
		t.Fatalf("disabled gas error = %#v", preview["rows"])
	}
	cw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "禁用表.csv", raw)
	result := meterRecordImportCommitData(t, cw)
	if num(result["created"]) != 1 || len(result["failed"].([]interface{})) != 1 {
		t.Fatalf("disabled gas commit = %#v", result)
	}

	cases := []struct {
		name     string
		filename string
		raw      []byte
		want     string
	}{
		{"缺少读数表头", "x.csv", meterRecordImportTestCSV([][]string{{"房号", "备注"}, {"H1", "x"}}), "至少需要"},
		{"缺少房号表头", "x.csv", meterRecordImportTestCSV([][]string{{"电表", "备注"}, {"1", "x"}}), "缺少「房号」"},
		{"只有表头没有读数", "x.csv", meterRecordImportTestCSV([][]string{{"房号", "电表"}, {"H1", ""}}), "没有可导入的抄表数据"},
		{"扩展名不支持", "x.xls", []byte("随便"), ".xlsx"},
		{"空文件", "x.csv", []byte{}, "文件为空"},
	}
	for _, tc := range cases {
		w := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
			"/api/rental/meter-records/import/preview", "2026-12", tc.filename, tc.raw)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("%s = %d %s, want 400 containing %q", tc.name, w.Code, w.Body.String(), tc.want)
		}
	}
}

func TestMeterRecordImportPermissionsLedgerScopeAndTemplate(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "mri-owner")
	shared := createSharedLedger(t, env, owner.token, "MRI共享台账")
	room := seedMeterRecordImportRoom(t, env, owner.userID, shared, Room{RoomNo: "SHR1"})
	raw := meterRecordImportTestCSV([][]string{
		{"房号", "电表"},
		{"SHR1", "9"},
	})

	viewerID, viewerToken := mkUser(t, env, "mri-viewer", UserStatusActive)
	addActiveMember(t, env, shared, viewerID, ModulePerms{ModuleMeters: PermView})
	if w := doMeterRecordImportMultipart(env, viewerToken, shared,
		"/api/rental/meter-records/import/preview", "2026-12", "x.csv", raw); w.Code != http.StatusForbidden {
		t.Fatalf("viewer preview = %d %s, want 403", w.Code, w.Body.String())
	}
	req := httptest.NewRequest(http.MethodGet,
		"/api/rental/meter-records/import/template?period=2026-12&ledger_id="+itoa(shared), nil)
	req.Header.Set("Authorization", "Bearer "+viewerToken)
	tw := httptest.NewRecorder()
	env.r.ServeHTTP(tw, req)
	if tw.Code != http.StatusOK {
		t.Fatalf("viewer template = %d %s", tw.Code, tw.Body.String())
	}

	editorID, editorToken := mkUser(t, env, "mri-editor", UserStatusActive)
	addActiveMember(t, env, shared, editorID, ModulePerms{ModuleMeters: PermEdit})
	cw := doMeterRecordImportMultipart(env, editorToken, shared,
		"/api/rental/meter-records/import/commit", "2026-12", "x.csv", raw)
	if cw.Code != http.StatusOK {
		t.Fatalf("editor commit = %d %s", cw.Code, cw.Body.String())
	}
	var count int64
	env.db.Model(&MeterRecord{}).Where("room_id = ? AND period = ?", room.ID, "2026-12").Count(&count)
	if count != 1 {
		t.Fatalf("editor commit created %d records", count)
	}

	// 不指定台账：抄表导入必须指定明确台账。
	if w := doMeterRecordImportMultipart(env, owner.token, 0,
		"/api/rental/meter-records/import/preview", "2026-12", "x.csv", raw); w.Code != http.StatusBadRequest {
		t.Fatalf("missing ledger preview = %d %s, want 400", w.Code, w.Body.String())
	}

	// 跨台账房源不能导入。
	other := newPersonalLedger(t, env, "mri-other")
	seedMeterRecordImportRoom(t, env, other.userID, other.ledgerID, Room{RoomNo: "FOREIGN1"})
	foreignRaw := meterRecordImportTestCSV([][]string{
		{"房号", "电表"},
		{"FOREIGN1", "1"},
	})
	fpw := doMeterRecordImportMultipart(env, owner.token, shared,
		"/api/rental/meter-records/import/preview", "2026-12", "foreign.csv", foreignRaw)
	fpreview := meterRecordImportPreviewData(t, fpw)
	if num(fpreview["summary"].(map[string]interface{})["invalid"]) != 1 {
		t.Fatalf("foreign room preview = %#v", fpreview["summary"])
	}
	if w := doMeterRecordImportMultipart(env, owner.token, shared,
		"/api/rental/meter-records/import/commit", "2026-12", "foreign.csv", foreignRaw); w.Code != http.StatusBadRequest {
		t.Fatalf("foreign room commit = %d %s, want 400", w.Code, w.Body.String())
	}
}

func TestMeterRecordImportCommitRollbackOnDBFailure(t *testing.T) {
	env := setupEnv(t)
	room1 := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "RB1"})
	room2 := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "RB2"})
	raw := meterRecordImportTestCSV([][]string{
		{"房号", "电表"},
		{"RB1", "1"},
		{"RB2", "2"},
	})
	if err := env.db.Exec(fmt.Sprintf(
		"CREATE TRIGGER fail_meter_import BEFORE INSERT ON meter_records WHEN NEW.room_id = %d BEGIN SELECT RAISE(ABORT, 'forced import failure'); END",
		room2.ID)).Error; err != nil {
		t.Fatalf("create fail trigger: %v", err)
	}
	w := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "rollback.csv", raw)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("forced import commit = %d %s, want 500", w.Code, w.Body.String())
	}
	var count int64
	env.db.Model(&MeterRecord{}).Where("room_id IN ?", []uint{room1.ID, room2.ID}).Count(&count)
	if count != 0 {
		t.Fatalf("rollback left %d meter records", count)
	}
	env.db.Model(&database.AuditLog{}).Where("action = ?", "rental_meter_record_import").Count(&count)
	if count != 0 {
		t.Fatal("failed import must not write success audit")
	}
}

func TestMeterRecordImportSingleMeterAndManualParity(t *testing.T) {
	env := setupEnv(t)
	today := time.Now().Format("2006-01-02")
	roomWater := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "SINGLE-W"})
	roomElec := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "SINGLE-E"})
	roomGas := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "SINGLE-G"})
	roomMulti := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "SINGLE-M"})
	roomManual := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "SINGLE-MAN"})

	// 1) 只有「房号 + 水表读数」两列：只导入水表。
	waterRaw := meterRecordImportTestCSV([][]string{
		{"房号", "水表读数"},
		{"SINGLE-W", "12"},
	})
	pw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/preview", "2026-12", "只导水表.csv", waterRaw)
	preview := meterRecordImportPreviewData(t, pw)
	summary := preview["summary"].(map[string]interface{})
	if num(summary["total"]) != 1 || num(summary["valid"]) != 1 || num(summary["new"]) != 1 {
		t.Fatalf("water-only preview = %#v", summary)
	}
	cw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "只导水表.csv", waterRaw)
	if r := meterRecordImportCommitData(t, cw); num(r["created"]) != 1 || num(r["updated"]) != 0 {
		t.Fatalf("water-only commit = %#v", r)
	}

	// 2) 只有「房间号 + 电表」两列：只导入电表。
	elecRaw := meterRecordImportTestCSV([][]string{
		{"房间号", "电表"},
		{"SINGLE-E", "34"},
	})
	cw = doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "只导电表.csv", elecRaw)
	if r := meterRecordImportCommitData(t, cw); num(r["created"]) != 1 || num(r["updated"]) != 0 {
		t.Fatalf("elec-only commit = %#v", r)
	}

	// 3) 只导入燃气表（表头只写「燃气表」也能识别）。
	gasRaw := meterRecordImportTestCSV([][]string{
		{"房号", "燃气表"},
		{"SINGLE-G", "23"},
	})
	cw = doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "只导燃气表.csv", gasRaw)
	if r := meterRecordImportCommitData(t, cw); num(r["created"]) != 1 || num(r["updated"]) != 0 {
		t.Fatalf("gas-only commit = %#v", r)
	}

	// 4) 三种表一起导入。
	multiRaw := meterRecordImportTestCSV([][]string{
		{"房号", "水表读数", "电表读数", "燃气表读数"},
		{"SINGLE-M", "5", "6", "7"},
	})
	cw = doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "多表.csv", multiRaw)
	if r := meterRecordImportCommitData(t, cw); num(r["created"]) != 1 || num(r["updated"]) != 0 {
		t.Fatalf("multi-meter commit = %#v", r)
	}

	// 手动页面「录入读数」等效请求：只填水表，新建记录时其余读数补 0、抄表时间默认当天。
	w := env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomManual.ID, "period": "2026-12", "water": 12, "read_at": today,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("manual upsert = %d %s", w.Code, w.Body.String())
	}
	loadRec := func(roomID uint, period string) MeterRecord {
		t.Helper()
		var rec MeterRecord
		if err := env.db.Where("room_id = ? AND period = ? AND org_id = ?", roomID, period, env.personalLedger).First(&rec).Error; err != nil {
			t.Fatalf("load record room=%d period=%s: %v", roomID, period, err)
		}
		return rec
	}
	recW := loadRec(roomWater.ID, "2026-12")
	recE := loadRec(roomElec.ID, "2026-12")
	recG := loadRec(roomGas.ID, "2026-12")
	recM := loadRec(roomMulti.ID, "2026-12")
	recManual := loadRec(roomManual.ID, "2026-12")
	if recW.Water != 12 || recW.Elec != 0 || recW.Gas != 0 || recW.ReadAt != today ||
		recW.Note != "" || recW.AutoSettled {
		t.Fatalf("water-only imported record = %#v", recW)
	}
	if recE.Water != 0 || recE.Elec != 34 || recE.Gas != 0 || recE.ReadAt != today {
		t.Fatalf("elec-only imported record = %#v", recE)
	}
	if recG.Water != 0 || recG.Elec != 0 || recG.Gas != 23 || recG.ReadAt != today {
		t.Fatalf("gas-only imported record = %#v", recG)
	}
	if recM.Water != 5 || recM.Elec != 6 || recM.Gas != 7 || recM.ReadAt != today {
		t.Fatalf("multi-meter imported record = %#v", recM)
	}
	if recW.Water != recManual.Water || recW.Elec != recManual.Elec || recW.Gas != recManual.Gas ||
		recW.ReadAt != recManual.ReadAt || recW.Note != recManual.Note || recW.AutoSettled != recManual.AutoSettled ||
		recW.BillWaterAmount != recManual.BillWaterAmount || recW.BillElecAmount != recManual.BillElecAmount ||
		recW.BillGasAmount != recManual.BillGasAmount {
		t.Fatalf("import/manual new record mismatch: import=%#v manual=%#v", recW, recManual)
	}

	// 5) 对同一房间同一账期再分别导入电表 / 水表：只覆盖本次导入的表种，不新增重复记录。
	elecAgain := meterRecordImportTestCSV([][]string{
		{"房间号", "电表"},
		{"SINGLE-W", "88"},
	})
	pw = doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/preview", "2026-12", "补录电表.csv", elecAgain)
	summary = meterRecordImportPreviewData(t, pw)["summary"].(map[string]interface{})
	if num(summary["total"]) != 1 || num(summary["valid"]) != 1 || num(summary["update"]) != 1 || num(summary["new"]) != 0 {
		t.Fatalf("elec update preview = %#v", summary)
	}
	cw = doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "补录电表.csv", elecAgain)
	if r := meterRecordImportCommitData(t, cw); num(r["updated"]) != 1 || num(r["created"]) != 0 {
		t.Fatalf("elec update commit = %#v", r)
	}
	waterAgain := meterRecordImportTestCSV([][]string{
		{"房号", "水表读数"},
		{"SINGLE-E", "56"},
	})
	cw = doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "补录水表.csv", waterAgain)
	if r := meterRecordImportCommitData(t, cw); num(r["updated"]) != 1 || num(r["created"]) != 0 {
		t.Fatalf("water update commit = %#v", r)
	}
	recW = loadRec(roomWater.ID, "2026-12")
	recE = loadRec(roomElec.ID, "2026-12")
	// 手动接口同样只改电表，与导入后字段保持一致。
	w = env.do(http.MethodPost, "/api/rental/meter-records", map[string]interface{}{
		"room_id": roomManual.ID, "period": "2026-12", "elec": 88,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("manual partial update = %d %s", w.Code, w.Body.String())
	}
	recManual = loadRec(roomManual.ID, "2026-12")
	if recW.Water != 12 || recW.Elec != 88 || recW.Gas != 0 || recW.ReadAt != today {
		t.Fatalf("water record after elec-only update = %#v", recW)
	}
	if recE.Water != 56 || recE.Elec != 34 || recE.Gas != 0 || recE.ReadAt != today {
		t.Fatalf("elec record after water-only update = %#v", recE)
	}
	if recW.Water != recManual.Water || recW.Elec != recManual.Elec || recW.Gas != recManual.Gas || recW.ReadAt != recManual.ReadAt {
		t.Fatalf("import/manual partial update mismatch: import=%#v manual=%#v", recW, recManual)
	}
	for _, roomID := range []uint{roomWater.ID, roomElec.ID, roomGas.ID, roomMulti.ID, roomManual.ID} {
		var count int64
		env.db.Model(&MeterRecord{}).Where("room_id = ? AND period = ?", roomID, "2026-12").Count(&count)
		if count != 1 {
			t.Fatalf("room %d has %d records for 2026-12, want 1", roomID, count)
		}
	}
}

func TestMeterRecordImportDuplicateFormsAndMatchingBoundaries(t *testing.T) {
	env := setupEnv(t)
	roomA := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{
		RoomNo: "DUPX", Community: "A区", Building: "1栋", Unit: "1单元",
	})
	roomB := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{
		RoomNo: "DUPX", Community: "B区", Building: "2栋", Unit: "1单元",
	})
	roomC := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "ONLYC"})

	raw := meterRecordImportTestCSV([][]string{
		{"房源ID", "小区", "楼栋", "单元", "房号", "账期", "水表读数", "电表读数", "备注"},
		{itoa(roomA.ID) + ".0", "A区", "1栋", "1单元", "DUPX", "2026/12", "10", "", ""},
		{"", "A区", "", "", " dupx ", "2026-12", "", "20", ""},
		{"", "", "", "", "DUPX", "2026-12", "30", "", ""},
		{itoa(roomA.ID), "B区", "", "", "DUPX", "2026-12", "40", "", ""},
		{"abc", "", "", "", "DUPX", "2026-12", "50", "", ""},
		{"", "B区", "2栋", "1单元", "DUPX", "2026-12", "", "60", ""},
		{"", "", "", "", "NOPE", "2026-12", "", "70", ""},
		{"", "A区", "1栋", "1单元", "DUPX", "bad", "", "80", ""},
		{"", "A区", "1栋", "1单元", "DUPX", "2026-01", "90", "", ""},
		{"", "", "", "", "ONLYC", "2026-02", "-5", "", ""},
		{"", "", "", "", "ONLYC", "2026-02", "77", "", ""},
	})
	pw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/preview", "2026-12", "重复与匹配边界.csv", raw)
	preview := meterRecordImportPreviewData(t, pw)
	summary := preview["summary"].(map[string]interface{})
	if num(summary["total"]) != 11 || num(summary["valid"]) != 4 || num(summary["invalid"]) != 7 || num(summary["new"]) != 4 {
		t.Fatalf("boundary preview summary = %#v", summary)
	}
	rows := preview["rows"].([]interface{})
	errByLine := map[int]string{}
	for _, item := range rows {
		m := item.(map[string]interface{})
		errByLine[int(num(m["line"]))] = meterRecordImportRowErrors(t, m)
	}
	if !strings.Contains(errByLine[3], "与第 2 行重复") {
		t.Fatalf("line 3 should be duplicate of line 2, got %q", errByLine[3])
	}
	for _, want := range []string{"匹配到多套房源"} {
		if !strings.Contains(errByLine[4], want) {
			t.Fatalf("line 4 missing %q: %q", want, errByLine[4])
		}
	}
	for line, wants := range map[int][]string{
		5: {"不一致"},
		6: {"不是有效的正整数"},
		8: {"房源不存在"},
		9: {"账期格式无法识别"},
		11: {"不能为负数"},
	} {
		for _, want := range wants {
			if !strings.Contains(errByLine[line], want) {
				t.Fatalf("line %d missing %q, got %q", line, want, errByLine[line])
			}
		}
	}
	if errByLine[2] != "" || errByLine[7] != "" || errByLine[10] != "" || errByLine[12] != "" {
		t.Fatalf("valid lines must be clean: %#v", errByLine)
	}

	cw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "重复与匹配边界.csv", raw)
	result := meterRecordImportCommitData(t, cw)
	if num(result["created"]) != 4 || num(result["updated"]) != 0 || num(result["total"]) != 11 {
		t.Fatalf("boundary commit = %#v", result)
	}
	if failed, _ := result["failed"].([]interface{}); len(failed) != 7 {
		t.Fatalf("boundary failed = %#v", failed)
	}
	var recA, recB, recC1, recC2 MeterRecord
	if err := env.db.Where("room_id = ? AND period = ? AND org_id = ?", roomA.ID, "2026-12", env.personalLedger).First(&recA).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Where("room_id = ? AND period = ? AND org_id = ?", roomB.ID, "2026-12", env.personalLedger).First(&recB).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Where("room_id = ? AND period = ? AND org_id = ?", roomA.ID, "2026-01", env.personalLedger).First(&recC1).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Where("room_id = ? AND period = ? AND org_id = ?", roomC.ID, "2026-02", env.personalLedger).First(&recC2).Error; err != nil {
		t.Fatal(err)
	}
	if recA.Water != 10 || recA.Elec != 0 {
		t.Fatalf("duplicate line must not apply elec 20 on top of line 2: %#v", recA)
	}
	if recB.Elec != 60 || recB.Water != 0 {
		t.Fatalf("room B record = %#v", recB)
	}
	if recC1.Water != 90 {
		t.Fatalf("same room different period must both import: %#v", recC1)
	}
	if recC2.Water != 77 {
		t.Fatalf("first invalid row must not block later valid row: %#v", recC2)
	}
	var count int64
	env.db.Model(&MeterRecord{}).Where("room_id = ? AND period = ?", roomA.ID, "2026-12").Count(&count)
	if count != 1 {
		t.Fatalf("room A 2026-12 record count = %d, want 1", count)
	}
}

func TestMeterRecordImportHeaderAfterBlankRowsXLSX(t *testing.T) {
	env := setupEnv(t)
	room := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{RoomNo: "BLANKHDR"})
	rows := make([][]string, 0, 15)
	for i := 0; i < 12; i++ {
		rows = append(rows, []string{})
	}
	rows = append(rows,
		[]string{"现场抄表清单"},
		[]string{"房号", "水表读数"},
		[]string{"BLANKHDR", "9"},
	)
	raw := meterRecordImportTestXLSX(t, rows)
	pw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/preview", "2026-12", "前有空行.xlsx", raw)
	preview := meterRecordImportPreviewData(t, pw)
	summary := preview["summary"].(map[string]interface{})
	if num(summary["total"]) != 1 || num(summary["valid"]) != 1 || num(summary["new"]) != 1 {
		t.Fatalf("blank rows header preview = %#v", summary)
	}
	cw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/commit", "2026-12", "前有空行.xlsx", raw)
	if r := meterRecordImportCommitData(t, cw); num(r["created"]) != 1 {
		t.Fatalf("blank rows header commit = %#v", r)
	}
	var rec MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", room.ID, "2026-12").First(&rec).Error; err != nil {
		t.Fatal(err)
	}
	if rec.Water != 9 || rec.Elec != 0 || rec.Gas != 0 {
		t.Fatalf("blank rows header record = %#v", rec)
	}
}
