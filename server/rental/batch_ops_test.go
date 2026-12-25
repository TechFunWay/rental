package rental

// batch_ops_test.go — 列表批量操作（批量删除 / 归档 / 恢复 / 撤回）回归：
//  1. 部分可删、部分被业务保护拦下 → 能删的删掉，不能删的逐条给出原因；
//  2. 不存在的 ID 计入失败并写明原因，不中断整批；
//  3. 空选择直接 400；
//  4. 批量归档/恢复、批量撤回收款同样逐条汇总。

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"time"
)

type batchResp struct {
	Total      int
	Success    int
	SuccessIDs []uint
	Failed     []BatchItemFailure
	Raw        map[string]interface{}
}

func batchCall(t *testing.T, env *testEnv, path string, body interface{}) batchResp {
	t.Helper()
	w := env.do(http.MethodPost, path, body)
	if w.Code != http.StatusOK {
		t.Fatalf("POST %s = %d %s", path, w.Code, w.Body.String())
	}
	m := decodeBody(t, w)
	if num(m["code"]) != 0 {
		t.Fatalf("POST %s code != 0: %s", path, w.Body.String())
	}
	data := m["data"].(map[string]interface{})
	out := batchResp{
		Total:   int(num(data["total"])),
		Success: int(num(data["success"])),
		Raw:     data,
	}
	if raw, ok := data["success_ids"].([]interface{}); ok {
		for _, v := range raw {
			out.SuccessIDs = append(out.SuccessIDs, uint(num(v)))
		}
	}
	if raw, ok := data["failed"].([]interface{}); ok {
		for _, v := range raw {
			item := v.(map[string]interface{})
			out.Failed = append(out.Failed, BatchItemFailure{
				ID:     uint(num(item["id"])),
				Name:   str(item["name"]),
				Reason: str(item["reason"]),
			})
		}
	}
	return out
}

func str(v interface{}) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func TestBatchDeleteRoomsPartialSuccess(t *testing.T) {
	env := setupEnv(t)
	r1 := env.seedRoom("B101", 1000, 0)
	r2 := env.seedRoom("B102", 1000, 0) // 有账单 → 不能删
	r3 := env.seedRoom("B103", 1000, 0) // 有在租租户 → 不能删
	env.seedTenant(r3, "在租客")

	bill := Bill{RoomID: r2, LedgerID: env.personalLedger, UserID: env.adminID, Period: "2026-12", RoomNo: "B102", TotalAmount: 100}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatalf("seed bill: %v", err)
	}

	res := batchCall(t, env, "/api/rental/rooms/batch-delete", map[string]interface{}{
		"ids": []uint{r1, r2, r3, 999999},
	})
	if res.Total != 4 || res.Success != 1 {
		t.Fatalf("total=%d success=%d, want 4/1; body=%v", res.Total, res.Success, res.Raw)
	}
	if len(res.SuccessIDs) != 1 || res.SuccessIDs[0] != r1 {
		t.Fatalf("success_ids=%v, want [%d]", res.SuccessIDs, r1)
	}
	if len(res.Failed) != 3 {
		t.Fatalf("failed=%v, want 3", res.Failed)
	}
	reasons := map[uint]string{}
	for _, f := range res.Failed {
		reasons[f.ID] = f.Reason
		if f.Reason == "" {
			t.Errorf("failure %d missing reason", f.ID)
		}
	}
	if !strings.Contains(reasons[r2], "账单") {
		t.Errorf("room %d failure reason = %q, want mention 账单", r2, reasons[r2])
	}
	if !strings.Contains(reasons[r3], "在租") {
		t.Errorf("room %d failure reason = %q, want mention 在租", r3, reasons[r3])
	}
	if !strings.Contains(reasons[999999], "不存在") {
		t.Errorf("missing room reason = %q", reasons[999999])
	}

	var left []Room
	env.db.Where("id IN ?", []uint{r1, r2, r3}).Find(&left)
	if len(left) != 2 {
		t.Fatalf("remaining rooms = %d, want 2", len(left))
	}
	for _, r := range left {
		if r.ID == r1 {
			t.Fatalf("room %d should be deleted", r1)
		}
	}

	// 空选择 → 400
	w := env.do(http.MethodPost, "/api/rental/rooms/batch-delete", map[string]interface{}{"ids": []uint{}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("empty ids = %d, want 400", w.Code)
	}
}

func TestBatchArchiveRestoreRoomsPartial(t *testing.T) {
	env := setupEnv(t)
	r1 := env.seedRoom("A201", 1000, 0)
	r2 := env.seedRoom("A202", 1000, 0)
	env.seedTenant(r2, "在租客")

	res := batchCall(t, env, "/api/rental/rooms/batch-archive", map[string]interface{}{"ids": []uint{r1, r2}})
	if res.Total != 2 || res.Success != 1 || len(res.Failed) != 1 || res.Failed[0].ID != r2 {
		t.Fatalf("archive result = %+v", res)
	}
	if !strings.Contains(res.Failed[0].Reason, "在租") {
		t.Fatalf("archive failure reason = %q", res.Failed[0].Reason)
	}
	var room Room
	if err := env.db.First(&room, r1).Error; err != nil || !room.Archived {
		t.Fatalf("room %d should be archived: %+v err=%v", r1, room, err)
	}

	res = batchCall(t, env, "/api/rental/rooms/batch-restore", map[string]interface{}{"ids": []uint{r1, 999999}})
	if res.Total != 2 || res.Success != 1 || len(res.Failed) != 1 || res.Failed[0].ID != 999999 {
		t.Fatalf("restore result = %+v", res)
	}
	room = Room{}
	if err := env.db.First(&room, r1).Error; err != nil || room.Archived {
		t.Fatalf("room %d should be restored: %+v err=%v", r1, room, err)
	}
}

func TestBatchDeleteTenantsPartialSuccess(t *testing.T) {
	env := setupEnv(t)
	room := env.seedRoom("T301", 1000, 0)
	t1 := env.seedTenant(room, "可删租客")
	t2 := env.seedTenant(room, "已收款租客")
	t3 := env.seedTenant(room, "已退租租客")

	// t2 有已收款账单 → 受保护
	paidBill := Bill{RoomID: room, TenantID: t2, LedgerID: env.personalLedger, UserID: env.adminID, Period: "2026-11", RoomNo: "T301", TotalAmount: 1000, PaidAmount: 1000}
	if err := env.db.Create(&paidBill).Error; err != nil {
		t.Fatalf("seed paid bill: %v", err)
	}
	// t3 有退租结算单 → 受保护
	settlement := CheckoutSettlement{SettlementNo: "ST-BATCH-1", TenantID: t3, LedgerID: env.personalLedger, RoomID: room}
	if err := env.db.Create(&settlement).Error; err != nil {
		t.Fatalf("seed settlement: %v", err)
	}

	res := batchCall(t, env, "/api/rental/tenants/batch-delete", map[string]interface{}{"ids": []uint{t1, t2, t3, 999999}})
	if res.Total != 4 || res.Success != 1 {
		t.Fatalf("total=%d success=%d, want 4/1; failed=%v", res.Total, res.Success, res.Failed)
	}
	if len(res.SuccessIDs) != 1 || res.SuccessIDs[0] != t1 {
		t.Fatalf("success_ids=%v, want [%d]", res.SuccessIDs, t1)
	}
	reasons := map[uint]string{}
	for _, f := range res.Failed {
		reasons[f.ID] = f.Reason
	}
	if !strings.Contains(reasons[t2], "已收款") {
		t.Errorf("tenant %d reason = %q", t2, reasons[t2])
	}
	if !strings.Contains(reasons[t3], "退租结算") {
		t.Errorf("tenant %d reason = %q", t3, reasons[t3])
	}
	if !strings.Contains(reasons[999999], "不存在") {
		t.Errorf("missing tenant reason = %q", reasons[999999])
	}

	var count int64
	env.db.Model(&Tenant{}).Where("id IN ?", []uint{t1, t2, t3}).Count(&count)
	if count != 2 {
		t.Fatalf("remaining tenants = %d, want 2", count)
	}
}

func TestBatchDeleteBillsPartialSuccess(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "BL401", 1000, 0, 0)
	b1 := uint(num(createBillFor(t, env, room.ID, "2026-10")["id"]))
	b2 := uint(num(createBillFor(t, env, room.ID, "2026-11")["id"]))

	// b2 已收金额 → 不能删
	if err := env.db.Model(&Bill{}).Where("id = ?", b2).Update("paid_amount", 500).Error; err != nil {
		t.Fatalf("mark bill paid: %v", err)
	}

	res := batchCall(t, env, "/api/rental/bills/batch-delete", map[string]interface{}{"ids": []uint{b1, b2, 999999}})
	if res.Total != 3 || res.Success != 1 || len(res.SuccessIDs) != 1 || res.SuccessIDs[0] != b1 {
		t.Fatalf("bills batch delete = %+v", res)
	}
	if len(res.Failed) != 2 {
		t.Fatalf("failed = %v, want 2", res.Failed)
	}
	for _, f := range res.Failed {
		if f.ID == b2 && !strings.Contains(f.Reason, "收款") {
			t.Errorf("paid bill reason = %q", f.Reason)
		}
		if f.ID == 999999 && f.Reason == "" {
			t.Errorf("missing bill should carry reason")
		}
	}
	var count int64
	env.db.Model(&Bill{}).Where("id IN ?", []uint{b1, b2}).Count(&count)
	if count != 1 {
		t.Fatalf("remaining bills = %d, want 1", count)
	}
}

func TestBatchReversePaymentsPartialSuccess(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "PR501", 1000, 0, 0)
	bill := createBillFor(t, env, room.ID, "2026-12")
	billID := uint(num(bill["id"]))

	var paymentIDs []uint
	for _, amount := range []float64{400, 300} {
		w := env.do(http.MethodPost, fmt.Sprintf("/api/rental/bills/%d/pay", billID), map[string]interface{}{
			"amount": amount, "items": rentalPayItems(amount), "paid_at": time.Now().Format("2006-01-02T15:04"),
		})
		if w.Code != http.StatusOK {
			t.Fatalf("pay %.0f: %d %s", amount, w.Code, w.Body.String())
		}
		_, payments := billDetailForTest(t, env, billID)
		paymentIDs = paymentIDs[:0]
		for _, p := range payments {
			pm := p.(map[string]interface{})
			paymentIDs = append(paymentIDs, uint(num(pm["id"])))
		}
	}
	if len(paymentIDs) != 2 {
		t.Fatalf("payments = %v", paymentIDs)
	}

	// 不填理由 → 400
	w := env.do(http.MethodPost, "/api/rental/payments/batch-reverse", map[string]interface{}{"ids": paymentIDs})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("batch reverse without reason = %d, want 400", w.Code)
	}

	res := batchCall(t, env, "/api/rental/payments/batch-reverse", map[string]interface{}{
		"ids": append(append([]uint{}, paymentIDs...), 999999), "reason": "测试批量撤回",
	})
	if res.Total != 3 || res.Success != 2 {
		t.Fatalf("reverse total=%d success=%d, want 3/2; failed=%v", res.Total, res.Success, res.Failed)
	}
	if len(res.Failed) != 1 || res.Failed[0].ID != 999999 || res.Failed[0].Reason == "" {
		t.Fatalf("reverse failed = %v", res.Failed)
	}

	// 已撤回的再撤回 → 跳过并写明原因，不重复撤回
	res = batchCall(t, env, "/api/rental/payments/batch-reverse", map[string]interface{}{
		"ids": paymentIDs[:1], "reason": "重复撤回",
	})
	if res.Total != 1 || res.Success != 0 || len(res.Failed) != 1 || !strings.Contains(res.Failed[0].Reason, "已撤回") {
		t.Fatalf("repeat reverse = %+v", res)
	}

	detail, _ := billDetailForTest(t, env, billID)
	if num(detail["paid_amount"]) != 0 {
		t.Fatalf("paid_amount after batch reverse = %v, want 0", detail["paid_amount"])
	}
}