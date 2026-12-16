// ledger_cascade_delete_test.go — 方案 A：删除共同台账时级联删掉其下全部业务数据（含收款流水）。
// 用户 2026-12-14 定：删除要二次提示、删除后无法恢复。
package rental

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"smallgo/server/database"
)

func TestLedgerDeletePreviewAndCascade(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "cascade-owner")
	ledgerID := createSharedLedger(t, env, owner.token, "级联删除台账")

	// 铺数据：房源 + 租户 + 账单 + 收款（有收款记录正是旧逻辑删不掉的场景）。
	room := Room{UserID: env.adminID, LedgerID: ledgerID, RoomNo: "C1", DefaultRent: 1000}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	tenant := Tenant{UserID: env.adminID, LedgerID: ledgerID, RoomID: room.ID, Name: "级联客", Active: true}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	bill := Bill{UserID: env.adminID, LedgerID: ledgerID, RoomID: room.ID, RoomNo: "C1", Period: "2026-12", TotalAmount: 1000, Payable: 1000}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	pay := Payment{UserID: env.adminID, LedgerID: ledgerID, BillID: bill.ID, Amount: 1000, PaidAt: time.Now()}
	if err := env.db.Create(&pay).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&Bill{}).Where("id = ?", bill.ID).Update("paid_amount", 1000).Error; err != nil {
		t.Fatal(err)
	}

	// 删除预览：统计必须报出这些数据。
	w := doJSON(env.r, http.MethodGet, "/api/rental/ledgers/"+itoa(ledgerID)+"/delete-preview", owner.token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", w.Code, w.Body.String())
	}
	stats := field(t, decodeBody(t, w), "data", "stats").([]interface{})
	counts := map[string]float64{}
	for _, raw := range stats {
		m, _ := raw.(map[string]interface{})
		counts[m["key"].(string)] = num(m["count"])
	}
	if counts["rooms"] != 1 || counts["tenants"] != 1 || counts["bills"] != 1 || counts["payments"] != 1 {
		t.Fatalf("预览统计不对：%v", counts)
	}

	// 不带 cascade：仍拦住（老行为不变）。
	if w := doJSON(env.r, http.MethodDelete, "/api/rental/ledgers/"+itoa(ledgerID), owner.token, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("无 cascade 删除有数据台账应 400，got %d %s", w.Code, w.Body.String())
	}

	// 文件：本台账目录与另一台账目录各造一个文件，验证只删本台账。
	attRoot := filepath.Join(t.TempDir(), "attachments")
	attachmentsDirOverride = attRoot
	t.Cleanup(func() { attachmentsDirOverride = "" })
	mine := filepath.Join(attRoot, "ledger-"+itoa(ledgerID), "2026", "12", "14", "v.png")
	other := filepath.Join(attRoot, "ledger-999999", "2026", "12", "14", "keep.png")
	for _, p := range []string{mine, other} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 带 cascade=true：删成功，数据清零。
	if w := doJSON(env.r, http.MethodDelete, "/api/rental/ledgers/"+itoa(ledgerID)+"?cascade=true", owner.token, nil); w.Code != http.StatusOK {
		t.Fatalf("cascade delete: %d %s", w.Code, w.Body.String())
	}
	for _, tbl := range []string{"rooms", "tenants", "bills", "payments"} {
		var n int64
		env.db.Table(tbl).Where("org_id = ?", ledgerID).Count(&n)
		if n != 0 {
			t.Fatalf("级联后 %s 仍残留 %d 行", tbl, n)
		}
	}
	var ledgerLeft int64
	env.db.Model(&Ledger{}).Where("id = ?", ledgerID).Count(&ledgerLeft)
	if ledgerLeft != 0 {
		t.Fatal("台账行未删除")
	}
	if _, err := os.Stat(mine); !os.IsNotExist(err) {
		t.Fatal("本台账附件目录未清理")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("误删其它台账目录：%v", err)
	}
	// 审计留痕：级联删除要有记录（不可恢复的操作必须可追溯）。
	var auditN int64
	env.db.Model(&database.AuditLog{}).Where("action = ? AND target_id = ?", "rental_ledger_delete", ledgerID).Count(&auditN)
	if auditN == 0 {
		t.Fatal("级联删除缺少审计记录")
	}
}

// 个人台账即使 cascade=true 也不能删（原有硬约束不变）。
func TestLedgerCascadeDeletePersonalStillBlocked(t *testing.T) {
	env := setupEnv(t)
	w := doJSON(env.r, http.MethodDelete, "/api/rental/ledgers/"+itoa(env.personalLedger)+"?cascade=true", env.token, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("个人台账删：%d %s", w.Code, w.Body.String())
	}
}
