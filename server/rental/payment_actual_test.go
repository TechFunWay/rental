// payment_actual_test.go — 实收金额、收款方式、收款凭证与统计口径（2026-12-13 粉丝需求）。
//
// 关键不变式：账单核销只看 payments.amount，实收只是统计口径；
// 未填实收的老流水在两种口径下必须给出完全相同的数字。
package rental

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// payWithActual 用给定的入账/实收/方式/凭证登记一笔收款，返回响应。
func payWithActual(t *testing.T, env *testEnv, billID uint, amount, actual float64, method string, vouchers []uint) *httptest.ResponseRecorder {
	t.Helper()
	body := map[string]interface{}{
		"amount": amount, "note": "现场收款", "request_id": fmt.Sprintf("pay-%d-%d", billID, time.Now().UnixNano()),
	}
	if actual > 0 {
		body["actual_amount"] = actual
	}
	if method != "" {
		body["pay_method"] = method
	}
	if len(vouchers) > 0 {
		body["voucher_ids"] = vouchers
	}
	return env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), body)
}

func TestPaymentActualAmountKeepsBillInvariant(t *testing.T) {
	env := setupEnv(t)
	room := env.seedRoom("实收房", 1000, 0)
	_ = env.seedTenant(room, "房客甲")
	billID := env.createBill("实收房", "2026-04")

	// 应收 508.34，租客抹零只转 508。
	if w := payWithActual(t, env, billID, 508.34, 508, "微信", nil); w.Code != http.StatusOK {
		t.Fatalf("登记收款失败：%d %s", w.Code, w.Body.String())
	}
	var bill Bill
	if err := env.db.First(&bill, billID).Error; err != nil {
		t.Fatal(err)
	}
	if bill.PaidAmount != 508.34 {
		t.Fatalf("账单已收应按入账金额 508.34，got %v（实收不得改核销）", bill.PaidAmount)
	}
	var payment Payment
	if err := env.db.Where("bill_id = ?", billID).First(&payment).Error; err != nil {
		t.Fatal(err)
	}
	if payment.Amount != 508.34 || payment.ActualAmount != 508 {
		t.Fatalf("流水入账/实收 = %v/%v, want 508.34/508", payment.Amount, payment.ActualAmount)
	}
	if payment.PayMethod != "wechat" {
		t.Fatalf("收款方式未归一化：%q", payment.PayMethod)
	}

	// 列表带出实收与方式；口径切换只影响合计，不影响行数据。
	lw := env.do(http.MethodGet, "/api/rental/payments?pageSize=10", nil)
	list := field(t, decodeBody(t, lw), "data")
	items := list.(map[string]interface{})["items"].([]interface{})
	if len(items) != 1 {
		t.Fatalf("收款记录数 = %d", len(items))
	}
	row := items[0].(map[string]interface{})
	if num(row["actual_amount"]) != 508 || row["pay_method_label"] != "微信转账" {
		t.Fatalf("列表未带出实收口径：%v", row)
	}
	if num(row["amount"]) != 508.34 {
		t.Fatalf("列表入账金额被改了：%v", row)
	}
	summary := list.(map[string]interface{})["summary"].(map[string]interface{})
	if summary["basis"] != paymentStatAmount || num(summary["paid"]) != 508.34 || num(summary["actual"]) != 508 {
		t.Fatalf("合计 = %v", summary)
	}
	aw := env.do(http.MethodGet, "/api/rental/payments?basis=actual", nil)
	asummary := field(t, decodeBody(t, aw), "data", "summary").(map[string]interface{})
	if asummary["basis"] != paymentStatActual || num(asummary["basis_amount"]) != 508 {
		t.Fatalf("按实收的合计 = %v", asummary)
	}

	// 统计分析同样按口径取数。
	for _, tc := range []struct {
		basis string
		want  float64
	}{
		{paymentStatAmount, 508.34},
		{paymentStatActual, 508},
	} {
		aw := env.do(http.MethodGet, "/api/rental/analytics?months=12&basis="+tc.basis, nil)
		if aw.Code != http.StatusOK {
			t.Fatalf("统计失败：%d %s", aw.Code, aw.Body.String())
		}
		got := field(t, decodeBody(t, aw), "data", "summary", "received")
		if !almostEqual(num(got), tc.want) {
			t.Errorf("basis=%s 已收 = %v, want %v", tc.basis, got, tc.want)
		}
	}
}

func TestPaymentActualAmountValidation(t *testing.T) {
	env := setupEnv(t)
	room := env.seedRoom("校验房", 1000, 0)
	_ = env.seedTenant(room, "房客乙")
	billID := env.createBill("校验房", "2026-05")

	// 实收大于入账 → 明确拒绝（多交应走入账+结转）。
	if w := payWithActual(t, env, billID, 300, 350, "", nil); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "不能大于入账金额") {
		t.Fatalf("实收大于入账应被拒：%d %s", w.Code, w.Body.String())
	}
	// 非法收款方式 → 拒绝。
	if w := payWithActual(t, env, billID, 100, 100, "USDT", nil); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "收款方式") {
		t.Fatalf("非法收款方式应被拒：%d %s", w.Code, w.Body.String())
	}
	var count int64
	if err := env.db.Model(&Payment{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("校验失败不得留下流水，count=%d err=%v", count, err)
	}
	// 实收等于入账 → 存 0（等同未填），切换口径数字连续。
	if w := payWithActual(t, env, billID, 200, 200, "cash", nil); w.Code != http.StatusOK {
		t.Fatalf("等额实收登记失败：%d %s", w.Code, w.Body.String())
	}
	var p Payment
	if err := env.db.Where("bill_id = ?", billID).First(&p).Error; err != nil {
		t.Fatal(err)
	}
	if p.ActualAmount != 0 || p.PayMethod != "cash" {
		t.Fatalf("与入账相等应存 0，got %+v", p)
	}
}

// TestPaymentVoucherUploadBindAndCleanup 凭证：先上传挂账单 → 收款时绑定 → 列表计数 → 未绑定回收。
func TestPaymentVoucherUploadBindAndCleanup(t *testing.T) {
	env := setupEnv(t)
	attachmentsDirOverride = filepath.Join(t.TempDir(), "attachments")
	t.Cleanup(func() { attachmentsDirOverride = "" })

	room := env.seedRoom("凭证房", 1000, 0)
	_ = env.seedTenant(room, "房客丙")
	billID := env.createBill("凭证房", "2026-06")
	base := fmt.Sprintf("/api/rental/bills/%d/payment-vouchers", billID)

	// 非图片要挡住（凭证只收截图/照片）。
	if w := uploadContract(t, env, base, "files", "假凭证.txt", []byte("hello")); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "只支持图片") {
		t.Fatalf("非图片凭证应被拒：%d %s", w.Code, w.Body.String())
	}

	w := uploadContract(t, env, base, "files", "转账记录.png", pngBytes(t))
	if w.Code != http.StatusOK {
		t.Fatalf("上传凭证失败：%d %s", w.Code, w.Body.String())
	}
	items := field(t, decodeBody(t, w), "data", "items").([]interface{})
	if len(items) != 1 {
		t.Fatalf("应回 1 条凭证：%v", items)
	}
	voucherID := uint(field(t, items[0].(map[string]interface{}), "id").(float64))

	// 未绑定时按 payment_id=0 能查到（收款弹窗刷新用）。
	if got := field(t, decodeBody(t, env.do(http.MethodGet, "/api/rental/payment-vouchers?bill_id="+fmt.Sprint(billID)+"&payment_id=0", nil)), "data").([]interface{}); len(got) != 1 {
		t.Fatalf("未绑定凭证列表 = %v", got)
	}

	// 绑定到本次收款。
	if w := payWithActual(t, env, billID, 260, 255, "微信", []uint{voucherID}); w.Code != http.StatusOK {
		t.Fatalf("带凭证收款失败：%d %s", w.Code, w.Body.String())
	}
	var bound PaymentVoucher
	if err := env.db.First(&bound, voucherID).Error; err != nil {
		t.Fatalf("凭证未落库：%v", err)
	}
	if bound.PaymentID == 0 {
		t.Fatalf("凭证未绑定到流水：%+v", bound)
	}

	// 列表要带出凭证张数，文件接口要能读回来。
	lw := env.do(http.MethodGet, "/api/rental/payments?pageSize=10", nil)
	row := field(t, decodeBody(t, lw), "data", "items").([]interface{})[0].(map[string]interface{})
	if num(row["voucher_count"]) != 1 {
		t.Fatalf("列表凭证张数 = %v", row["voucher_count"])
	}
	if fw := env.do(http.MethodGet, fmt.Sprintf("/api/rental/payment-vouchers/%d/file", voucherID), nil); fw.Code != http.StatusOK || fw.Body.Len() == 0 {
		t.Fatalf("读取凭证文件失败：%d %d 字节", fw.Code, fw.Body.Len())
	}

	// 删除凭证不影响收款与账单金额（只是去掉附件）。
	if dw := env.do(http.MethodDelete, fmt.Sprintf("/api/rental/payment-vouchers/%d", voucherID), nil); dw.Code != http.StatusOK {
		t.Fatalf("删除凭证失败：%d %s", dw.Code, dw.Body.String())
	}
	var bill Bill
	if err := env.db.First(&bill, billID).Error; err != nil || bill.PaidAmount != 260 {
		t.Fatalf("删凭证后账单已收应仍为 260，got %v err %v", bill.PaidAmount, err)
	}

	// 超时未绑定的凭证要被回收；已绑定的必须留下。
	extra := uploadContract(t, env, base, "files", "备用.png", pngBytes(t))
	if extra.Code != http.StatusOK {
		t.Fatalf("再传一张失败：%s", extra.Body.String())
	}
	extraID := uint(field(t, decodeBody(t, extra), "data", "items").([]interface{})[0].(map[string]interface{})["id"].(float64))
	staleBound := PaymentVoucher{UserID: env.adminID, LedgerID: env.personalLedger, BillID: billID, PaymentID: bound.PaymentID,
		FileName: "已绑.png", FilePath: "ledger-1/2020/01/01/keep.png"}
	if err := env.db.Create(&staleBound).Error; err != nil {
		t.Fatal(err)
	}
	// GORM 会把 created_at 当时间戳字段重新刷成当前时间，回拨只能用原生 SQL。
	if err := env.db.Exec("UPDATE payment_vouchers SET created_at = ? WHERE id = ?", time.Now().Add(-48*time.Hour), extraID).Error; err != nil {
		t.Fatal(err)
	}

	if got := cleanupUnboundPaymentVouchers(env.db, time.Now()); got != 1 {
		t.Fatalf("应只回收 1 张未绑定凭证，got %d", got)
	}
	var left []PaymentVoucher
	env.db.Find(&left)
	for _, v := range left {
		if v.ID == extraID {
			t.Fatalf("未绑定凭证没被清理：%+v", v)
		}
		if v.ID == staleBound.ID && v.PaymentID == 0 {
			t.Fatalf("已绑定凭证被误删")
		}
	}
}

// TestPaymentStatBasisConfigDefaultIsAmount 业务配置默认必须是「按入账」，
// 否则老用户升级当天所有报表数字会凭空变化（兼容性硬要求）。
func TestPaymentStatBasisConfigDefaultIsAmount(t *testing.T) {
	env := setupEnv(t)
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatalf("补种业务配置：%v", err)
	}
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatalf("重复补种必须幂等：%v", err)
	}
	var n int64
	if err := env.db.Model(&BusinessConfig{}).Where("`key` = ?", paymentStatBasisBusinessConfigKey).Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("统计口径配置行数 = %d err = %v", n, err)
	}
	if got := paymentStatBasisConfigValue(env.db); got != paymentStatAmount {
		t.Fatalf("默认口径 = %s, want amount（保持老数字）", got)
	}
	var row BusinessConfig
	if err := env.db.Where("`key` = ?", paymentStatBasisBusinessConfigKey).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Type != businessConfigTypeRadio || !strings.Contains(row.Options, paymentStatActual) {
		t.Fatalf("配置结构异常：%+v", row)
	}
	// 表达式：老流水（actual_amount=0）在实收口径下必须回落到入账金额。
	if paymentActualOf(100, 0) != 100 || paymentActualOf(100, 99.5) != 99.5 {
		t.Fatalf("实收回落口径异常")
	}
	if paymentAmountExpr(paymentStatAmount) != "amount" || !strings.Contains(paymentAmountExpr(paymentStatActual), "actual_amount") {
		t.Fatalf("统计表达式异常")
	}
}

// 未填实收必须存 0（未填 ≠ 等于入账）：否则列表会凭空多出一枚「抹零 0.00」徽章，
// 并且丢掉「登记时到底填没填」这个事实（2026-12-13 出海报时肉眼发现）。
func TestPaymentActualAmountOmittedStoresZero(t *testing.T) {
	env := setupEnv(t)
	room := env.seedRoom("未填房", 1000, 0)
	_ = env.seedTenant(room, "房客丙")
	billID := env.createBill("未填房", "2026-07")
	// 只填收款金额，不填实收
	if w := payWithActual(t, env, billID, 300, 0, "", nil); w.Code != http.StatusOK {
		t.Fatalf("收款失败：%d %s", w.Code, w.Body.String())
	}
	var p Payment
	if err := env.db.Where("bill_id = ?", billID).First(&p).Error; err != nil {
		t.Fatal(err)
	}
	if p.ActualAmount != 0 {
		t.Fatalf("未填实收应存 0，got %v", p.ActualAmount)
	}
	// 统计两种口径下合计必须相同
	for _, basis := range []string{paymentStatAmount, paymentStatActual} {
		res := env.do(http.MethodGet, "/api/rental/payments?basis="+basis, nil)
		if num(field(t, decodeBody(t, res), "data", "summary", "basis_amount")) != 300 {
			t.Fatalf("basis=%s 合计 = %v, want 300", basis, field(t, decodeBody(t, res), "data", "summary"))
		}
	}
	// 列表不得给出 actual_filled 误标
	lrow := field(t, decodeBody(t, env.do(http.MethodGet, "/api/rental/payments?pageSize=5", nil)), "data", "items").([]interface{})[0].(map[string]interface{})
	if lrow["actual_filled"] != false {
		t.Fatalf("未填实收被标成已填：%v", lrow)
	}
	if num(lrow["actual_amount"]) != 300 {
		t.Fatalf("实收回落值 = %v, want 300", lrow["actual_amount"])
	}
}

// 收款单据显示实收（2026-12-14 用户要求）：详情 / 批量 / 门户三个数据源都要带
// bill.actual_received；未填实收时必须等于已收（前端据此不加行，老单据外观不变）。
func TestBillReceiptPayloadCarriesActualReceived(t *testing.T) {
	env := setupEnv(t)
	room := env.seedRoom("单据房", 1000, 0)
	_ = env.seedTenant(room, "单据租客")

	// 账单 A：收款时填了实收 508（入账 508.34）
	billA := env.createBill("单据房", "2026-10")
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billA), map[string]interface{}{
		"amount": 508.34, "actual_amount": 508, "pay_method": "wechat",
	}); w.Code != http.StatusOK {
		t.Fatalf("A 收款失败：%d %s", w.Code, w.Body.String())
	}
	// 账单 B：正常收款，不填实收
	roomB := env.seedRoom("单据房B", 800, 0)
	_ = env.seedTenant(roomB, "单据租客B")
	billB := env.createBill("单据房B", "2026-10")
	if w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billB), map[string]interface{}{"amount": 800}); w.Code != http.StatusOK {
		t.Fatalf("B 收款失败：%d %s", w.Code, w.Body.String())
	}

	// 1) 详情接口
	dA := decodeBody(t, env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", billA), nil))
	if got := num(field(t, dA, "data", "bill", "actual_received")); !almostEqual(got, 508) {
		t.Fatalf("详情 A 实收合计 = %v, want 508", got)
	}
	dB := decodeBody(t, env.do(http.MethodGet, fmt.Sprintf("/api/rental/bills/%d", billB), nil))
	if got := num(field(t, dB, "data", "bill", "actual_received")); !almostEqual(got, 800) {
		t.Fatalf("详情 B 未填实收应回落 800，got %v", got)
	}

	// 2) 批量单据接口（打印单据/PDF 数据源）：一次查两张，不得互相串数
	batch := decodeBody(t, env.do(http.MethodGet, "/api/rental/bills/receipts?period_from=2026-10&period_to=2026-10", nil))
	rows, _ := field(t, batch, "data", "bills").([]interface{})
	seen := map[uint]float64{}
	for _, raw := range rows {
		m, _ := raw.(map[string]interface{})
		billMap, _ := m["bill"].(map[string]interface{})
		seen[uint(num(billMap["id"]))] = num(billMap["actual_received"])
	}
	if !almostEqual(seen[billA], 508) || !almostEqual(seen[billB], 800) {
		t.Fatalf("批量单据实收 = A:%v B:%v, want 508/800", seen[billA], seen[billB])
	}

	// 3) 门户接口：租户侧单据同样带实收；流水行补实收与方式，但不暴露凭证
	tenantUser, tenantTok := mkUser(t, env, "portal-receipt-user", UserStatusActive)
	_ = tenantUser
	var tenantRow Tenant
	if err := env.db.Where("room_id = ? AND name = ?", room, "单据租客").First(&tenantRow).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&tenantRow).Update("account_user_id", tenantUser).Error; err != nil {
		t.Fatal(err)
	}
	w := doJSON(env.r, http.MethodGet, fmt.Sprintf("/api/rental/portal/bills/%d/receipt", billA), tenantTok, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("门户单据 = %d %s", w.Code, w.Body.String())
	}
	pm := decodeBody(t, w)
	if got := num(field(t, pm, "data", "bill", "actual_received")); !almostEqual(got, 508) {
		t.Fatalf("门户实收合计 = %v, want 508", got)
	}
	pays, _ := field(t, pm, "data", "payments").([]interface{})
	if len(pays) != 1 {
		t.Fatalf("门户流水数 = %d", len(pays))
	}
	firstPay, _ := pays[0].(map[string]interface{})
	if !almostEqual(num(firstPay["actual_amount"]), 508) || firstPay["pay_method"] != "wechat" {
		t.Fatalf("门户流水未带实收/方式：%v", firstPay)
	}
	if _, leaked := firstPay["voucher_count"]; leaked {
		t.Fatalf("门户流水不得暴露凭证信息：%v", firstPay)
	}
}
