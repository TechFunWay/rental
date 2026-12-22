package rental

// fan_feedback_20261222_test.go — 2026-12-22 粉丝群反馈的回归用例：
//  1. 下月抄表模板用 Excel/WPS 录完，账期变成日期/序列号后仍能识别；抄表时间可导入；
//  2. 抄表开票弹窗填写的抄表时间写回当期抄表台账；
//  3. 收款时间 / 收款人落库，收款人默认当前登记用户；
//  4. 实收大于本次收款合计时按实收入账，多出部分结转到下期。

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"smallgo/server/database"
)

func fanMeterImportCSV(room Room, period, readAt string) []byte {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(meterImportColumns)
	_ = w.Write([]string{
		fmt.Sprintf("%d", room.ID), room.Community, room.Building, room.Unit, room.RoomNo,
		"逐单客", period,
		"0", "110", "0", "220", "0", "40",
		"", "", "", "粉丝反馈导入", readAt,
	})
	w.Flush()
	return buf.Bytes()
}

func TestMeterImportAcceptsExcelDatePeriodAndReadAt(t *testing.T) {
	env := setupEnv(t)
	cases := []struct{ roomNo, periodRaw, readAtRaw, wantReadAt string }{
		{"FAN22A", "2027/3/1", "2026/12/1", "2026-12-01"},
		{"FAN22B", "46447", "46357", "2026-12-01"}, // Excel 序列号：2027-03-01 / 2026-12-01
	}
	for _, tc := range cases {
		room := seedBillRequestRoom(t, env, tc.roomNo, 1000, 20, 30)
		raw := fanMeterImportCSV(*room, tc.periodRaw, tc.readAtRaw)
		pw := doMeterImportMultipart(env, "/api/rental/meter-import/preview", "2027-03", raw)
		if pw.Code != http.StatusOK {
			t.Fatalf("%s preview = %d %s", tc.roomNo, pw.Code, pw.Body.String())
		}
		preview := field(t, decodeBody(t, pw), "data").(map[string]interface{})
		summary := preview["summary"].(map[string]interface{})
		if num(summary["valid"]) != 1 || num(summary["invalid"]) != 0 {
			t.Fatalf("%s preview summary = %#v rows=%v", tc.roomNo, summary, preview["rows"])
		}
		row := preview["rows"].([]interface{})[0].(map[string]interface{})
		if row["read_at"] != tc.wantReadAt {
			t.Fatalf("%s preview read_at = %v, want %s", tc.roomNo, row["read_at"], tc.wantReadAt)
		}
		cw := doMeterImportMultipart(env, "/api/rental/meter-import/commit", "2027-03", raw)
		if cw.Code != http.StatusOK {
			t.Fatalf("%s commit = %d %s", tc.roomNo, cw.Code, cw.Body.String())
		}
		var rec MeterRecord
		if err := env.db.Where("room_id = ? AND period = ?", room.ID, "2027-03").First(&rec).Error; err != nil {
			t.Fatalf("%s meter record: %v", tc.roomNo, err)
		}
		if rec.ReadAt != tc.wantReadAt {
			t.Fatalf("%s meter read_at = %q, want %q", tc.roomNo, rec.ReadAt, tc.wantReadAt)
		}
	}
}

func TestMeterImportTemplateHasReadAtAndRejectsBadReadAt(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "FAN22C", 1000, 20, 30)
	w := env.do(http.MethodGet, "/api/rental/meter-import/template?period=2027-03&ledger_id="+itoa(env.personalLedger), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("template: %d %s", w.Code, w.Body.String())
	}
	records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(w.Body.String(), "\ufeff"))).ReadAll()
	if err != nil || len(records) == 0 {
		t.Fatalf("template csv: %v", err)
	}
	header := records[0]
	if len(header) != len(meterImportColumns) || header[len(header)-1] != "抄表时间" {
		t.Fatalf("template header = %v", header)
	}

	bad := fanMeterImportCSV(*room, "2027-03", "2026-13-40")
	pw := doMeterImportMultipart(env, "/api/rental/meter-import/preview", "2027-03", bad)
	if pw.Code != http.StatusOK {
		t.Fatalf("bad preview = %d %s", pw.Code, pw.Body.String())
	}
	preview := field(t, decodeBody(t, pw), "data").(map[string]interface{})
	if num(preview["summary"].(map[string]interface{})["invalid"]) != 1 {
		t.Fatalf("bad read_at should invalidate row: %#v", preview["summary"])
	}
	row := preview["rows"].([]interface{})[0].(map[string]interface{})
	errs := fmt.Sprint(row["errors"])
	if !strings.Contains(errs, "抄表时间格式") {
		t.Fatalf("bad read_at errors = %v", errs)
	}
}

func TestMeterImportReadAtDefaultsToday(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "FAN22D", 1000, 20, 30)
	raw := fanMeterImportCSV(*room, "2027-03", "")
	pw := doMeterImportMultipart(env, "/api/rental/meter-import/preview", "2027-03", raw)
	if pw.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", pw.Code, pw.Body.String())
	}
	preview := field(t, decodeBody(t, pw), "data").(map[string]interface{})
	row := preview["rows"].([]interface{})[0].(map[string]interface{})
	if row["read_at"] != time.Now().Format("2006-01-02") {
		t.Fatalf("blank read_at = %v, want today", row["read_at"])
	}
}

func TestBillReadAtFromMeterModalWritesBack(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "FAN22R", 1000, 0, 0)
	w := env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-09", "read_at": "2026-09-25",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create with read_at: %d %s", w.Code, w.Body.String())
	}
	bill := field(t, decodeBody(t, w), "data").(map[string]interface{})
	id := uint(num(bill["id"]))
	var rec MeterRecord
	if err := env.db.Where("room_id = ? AND period = ?", room.ID, "2026-09").First(&rec).Error; err != nil {
		t.Fatalf("meter record: %v", err)
	}
	if rec.ReadAt != "2026-09-25" {
		t.Fatalf("created meter read_at = %q, want 2026-09-25", rec.ReadAt)
	}

	// 不带 read_at 的编辑不覆盖已有抄表时间（其他客户端/弹窗没传时保留）。
	w = env.do(http.MethodPut, "/api/rental/bills/"+itoa(id), map[string]interface{}{
		"room_id": room.ID, "period": "2026-09", "remark": "只改备注",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("edit remark: %d %s", w.Code, w.Body.String())
	}
	env.db.Where("room_id = ? AND period = ?", room.ID, "2026-09").First(&rec)
	if rec.ReadAt != "2026-09-25" {
		t.Fatalf("remark-only edit changed read_at to %q", rec.ReadAt)
	}

	w = env.do(http.MethodPut, "/api/rental/bills/"+itoa(id), map[string]interface{}{
		"room_id": room.ID, "period": "2026-09", "read_at": "2026-09-28",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update read_at: %d %s", w.Code, w.Body.String())
	}
	env.db.Where("room_id = ? AND period = ?", room.ID, "2026-09").First(&rec)
	if rec.ReadAt != "2026-09-28" {
		t.Fatalf("updated meter read_at = %q, want 2026-09-28", rec.ReadAt)
	}

	w = env.do(http.MethodPut, "/api/rental/bills/"+itoa(id), map[string]interface{}{
		"room_id": room.ID, "period": "2026-09", "read_at": "2026-13-40",
	})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "抄表时间格式") {
		t.Fatalf("invalid read_at should 400: %d %s", w.Code, w.Body.String())
	}
}

func fanPaymentDetail(t *testing.T, env *testEnv, billID uint) (map[string]interface{}, []interface{}) {
	t.Helper()
	w := env.do(http.MethodGet, "/api/rental/bills/"+itoa(billID), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("bill detail: %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	payments, _ := data["payments"].([]interface{})
	return data, payments
}

func TestBillPayStoresPaidAtAndPayeeWithDefaults(t *testing.T) {
	env := setupEnv(t)
	if err := env.db.Model(&database.User{}).Where("id = ?", env.adminID).Update("display_name", "房东乙").Error; err != nil {
		t.Fatal(err)
	}
	room := seedBillRequestRoom(t, env, "FAN22P", 1000, 0, 0)
	bill := createBillFor(t, env, room.ID, "2026-08")
	id := uint(num(bill["id"]))

	// 明确填写的收款时间与收款人。
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", id), map[string]interface{}{
		"amount": 1000, "paid_at": "2026-08-05T09:30", "payee": "张会计",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("pay with paid_at/payee: %d %s", w.Code, w.Body.String())
	}
	_, payments := fanPaymentDetail(t, env, id)
	if len(payments) != 1 {
		t.Fatalf("payments = %v", payments)
	}
	pay := payments[0].(map[string]interface{})
	if fmt.Sprint(pay["payee"]) != "张会计" {
		t.Fatalf("payee = %v, want 张会计", pay["payee"])
	}
	if !strings.Contains(fmt.Sprint(pay["paid_at"]), "2026-08-05T09:30") {
		t.Fatalf("paid_at = %v, want 2026-08-05 09:30", pay["paid_at"])
	}
	var saved Payment
	if err := env.db.Where("bill_id = ?", id).First(&saved).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Payee != "张会计" || saved.PaidAt.Year() != 2026 || saved.PaidAt.Month() != 8 || saved.PaidAt.Day() != 5 || saved.PaidAt.Hour() != 9 || saved.PaidAt.Minute() != 30 {
		t.Fatalf("saved payment = %+v", saved)
	}

	// 不填时：收款人默认当前登记用户显示名；收款时间默认当前时间。
	room2 := seedBillRequestRoom(t, env, "FAN22Q", 800, 0, 0)
	bill2 := createBillFor(t, env, room2.ID, "2026-08")
	id2 := uint(num(bill2["id"]))
	w = env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", id2), map[string]interface{}{"amount": 800})
	if w.Code != http.StatusOK {
		t.Fatalf("default pay: %d %s", w.Code, w.Body.String())
	}
	_, payments2 := fanPaymentDetail(t, env, id2)
	pay2 := payments2[0].(map[string]interface{})
	if fmt.Sprint(pay2["payee"]) != "房东乙" {
		t.Fatalf("default payee = %v, want 房东乙", pay2["payee"])
	}
	var saved2 Payment
	env.db.Where("bill_id = ?", id2).First(&saved2)
	if diff := time.Since(saved2.PaidAt); diff < 0 || diff > 2*time.Minute {
		t.Fatalf("default paid_at = %v, not now", saved2.PaidAt)
	}

	// 收款列表与按收款人搜索：新字段要能查得到。
	lw := env.do(http.MethodGet, "/api/rental/payments?pageSize=20&keyword="+url.QueryEscape("张会计"), nil)
	if lw.Code != http.StatusOK || !strings.Contains(lw.Body.String(), "张会计") {
		t.Fatalf("payments keyword payee: %d %s", lw.Code, lw.Body.String())
	}
}

func TestBillPayRejectsBadPaidAtAndLongPayee(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "FAN22V", 1000, 0, 0)
	bill := createBillFor(t, env, room.ID, "2026-08")
	id := uint(num(bill["id"]))
	cases := []struct {
		body map[string]interface{}
		want string
	}{
		{map[string]interface{}{"amount": 1000, "paid_at": "not-a-time"}, "收款时间格式不正确"},
		{map[string]interface{}{"amount": 1000, "paid_at": "2099-01-01T10:00"}, "收款时间不能晚于当前时间"},
		{map[string]interface{}{"amount": 1000, "payee": strings.Repeat("名", 61)}, "收款人不能超过 60 个字"},
	}
	for _, tc := range cases {
		w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", id), tc.body)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("body %v: %d %s, want %q", tc.body, w.Code, w.Body.String(), tc.want)
		}
	}
	var n int64
	env.db.Model(&Payment{}).Where("bill_id = ?", id).Count(&n)
	if n != 0 {
		t.Fatalf("invalid payments were written: %d", n)
	}
}

// 实收 > 本次收款合计（2026-12-22 粉丝反馈）时前端按实收金额入账：
// 本次请求 amount=1200、项目分摊仍只摊到欠缴 1000，后端必须接受，
// 多出的 200 通过结转进入下一期（carry_in = -200）。
func TestBillPayOverpaymentCreditsAndCarriesForward(t *testing.T) {
	env := setupEnv(t)
	enableCarryover(t, env)
	room := seedBillRequestRoom(t, env, "FAN22O", 1000, 0, 0)
	bill := createBillFor(t, env, room.ID, "2026-08")
	id := uint(num(bill["id"]))
	w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", id), map[string]interface{}{
		"amount": 1200,
		"items":  []map[string]interface{}{{"key": feeKeyRent, "name": "租金", "amount": 1000}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("overpay by actual: %d %s", w.Code, w.Body.String())
	}
	after := env.fetchBill("2026-08", "FAN22O")
	if !almostEqual(num(after["paid_amount"]), 1200) || after["status"] != billStatusPaid {
		t.Fatalf("overpaid bill paid/status = %v/%v", after["paid_amount"], after["status"])
	}
	data, _ := fanPaymentDetail(t, env, id)
	rows := data["items"].([]interface{})
	for _, raw := range rows {
		it := raw.(map[string]interface{})
		if it["key"] == feeKeyRent && almostEqual(num(it["arrears"]), 0) {
			continue
		}
		t.Fatalf("overpaid item %v arrears=%v, want 0", it["key"], it["arrears"])
	}
	next := createBillFor(t, env, room.ID, "2026-09")
	if !almostEqual(num(next["carry_in"]), -200) || !almostEqual(num(next["payable"]), 800) {
		t.Fatalf("next month carry/payable = %v/%v, want -200/800", next["carry_in"], next["payable"])
	}
}
