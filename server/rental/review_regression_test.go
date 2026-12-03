package rental

import (
	"fmt"
	"net/http"
	"smallgo/server/database"
	"strings"
	"testing"
	"time"
)

func TestUserBindingRequiresCodeAndDoesNotLeakPhone(t *testing.T) {
	env := setupEnv(t)
	uid, token := registerLandlord(t, env, "victim-user")
	_, binderToken := registerLandlord(t, env, "binder-user")
	if err := env.db.Model(&database.User{}).Where("id = ?", uid).Update("status", UserStatusPending).Error; err != nil {
		t.Fatal(err)
	}
	room := Room{UserID: 3, LedgerID: 3, RoomNo: "BIND-ROOM", DefaultRent: 500}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	tenant := Tenant{UserID: 3, LedgerID: 3, RoomID: room.ID, Name: "待绑档案", Active: true}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/rental/tenants/%d/account", tenant.ID)
	w := doJSON(env.r, http.MethodPost, "/api/rental/tenant-accounts/candidates", binderToken, map[string]interface{}{"keyword": "victim"})
	if strings.Contains(w.Body.String(), "victim-user") {
		t.Fatal("未授权普通账号不应出现在候选列表")
	}
	if w = doJSON(env.r, http.MethodPost, path, binderToken, map[string]interface{}{"user_id": uid}); w.Code == http.StatusOK {
		t.Fatal("无授权码绑定成功")
	}
	w = doJSON(env.r, http.MethodPost, "/api/rental/portal/binding-code", token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("生成授权码 %d %s", w.Code, w.Body.String())
	}
	code := field(t, decodeBody(t, w), "data", "code").(string)
	w = doJSON(env.r, http.MethodPost, "/api/rental/tenant-accounts/candidates", binderToken, map[string]interface{}{"keyword": "victim", "code": code})
	if !strings.Contains(w.Body.String(), "victim-user") || strings.Contains(w.Body.String(), "phone") {
		t.Fatalf("授权候选响应异常: %s", w.Body.String())
	}
	// 另一台账的管理员不能消费该授权码。
	if w = doJSON(env.r, http.MethodPost, path, env.token, map[string]interface{}{"user_id": uid, "code": code}); w.Code == http.StatusOK {
		t.Fatal("跨台账绑定成功")
	}
	w = doJSON(env.r, http.MethodPost, path, binderToken, map[string]interface{}{"user_id": uid, "code": code})
	if w.Code != http.StatusOK {
		t.Fatalf("授权绑定失败 %d %s", w.Code, w.Body.String())
	}
	data := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if _, ok := data["phone"]; ok {
		t.Fatal("绑定响应泄露手机号")
	}
	if data["account_status"] != float64(UserStatusPending) {
		t.Fatalf("绑定响应状态不真实: %#v", data)
	}
}

func TestTOUNewTenantInitialReadingOverridesPreviousRegisters(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "TOU-MOVE", DefaultRent: 1000, ElecTou: true}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	old := Bill{LedgerID: room.LedgerID, RoomID: room.ID, Period: "2026-01", RoomNo: room.RoomNo, ElecTou: true, ElecPeakNow: 100, ElecValleyNow: 200}
	if err := env.db.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	tenant := Tenant{LedgerID: room.LedgerID, RoomID: room.ID, Name: "新租客", Active: true, MoveInDate: "2026-02-01", InitElec: 40}
	if err := env.db.Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	bill := newBillFromRoom(env.db, &room, "2026-02")
	if bill.ElecPeakLast != 40 || bill.ElecValleyLast != 0 || bill.ElecLast != 40 {
		t.Fatalf("峰谷底数未优先: %#v", bill)
	}
}

func TestAutoBillMonthEndAndCatchUp(t *testing.T) {
	env := setupEnv(t)
	roomID := seedRentRoom(t, env, "AUTO-31", 900)
	seedActiveTenant(t, env, roomID, "月末租客", 0)
	if err := setLedgerConfigValue(env.db, autobillModeConfigKey, autobillModeMonthly, env.personalLedger); err != nil {
		t.Fatal(err)
	}
	if err := setLedgerConfigValue(env.db, autobillDayConfigKey, "31", env.personalLedger); err != nil {
		t.Fatal(err)
	}
	if err := setLedgerConfigValue(env.db, autobillDayConfigKey, "32", env.personalLedger); err == nil {
		t.Fatal("应拒绝 32 号")
	}
	_ = setLedgerConfigValue(env.db, autobillDayConfigKey, "31", env.personalLedger)
	runAutoBill(env.db, time.Date(2026, 2, 28, 0, 30, 0, 0, time.Local))
	if got := countBills(t, env, roomID, "2026-02"); got != 1 {
		t.Fatalf("短月 31 号应按 28 号出账: %d", got)
	}
	runAutoBill(env.db, time.Date(2026, 3, 1, 0, 30, 0, 0, time.Local))
	if got := countBills(t, env, roomID, "2026-02"); got != 1 {
		t.Fatalf("补跑后 2 月应仍只有一单: %d", got)
	}
	if got := countBills(t, env, roomID, "2026-03"); got != 0 {
		t.Fatalf("3 月 31 号未到不应出账: %d", got)
	}
}

func TestBillCoverageSnapshotForNonAnchorMonth(t *testing.T) {
	env := setupEnv(t)
	room := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "Q-COVER", DefaultRent: 1000}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}
	if err := setLedgerConfigValue(env.db, "rental_pay_cycle", "quarterly", env.personalLedger); err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&Tenant{LedgerID: room.LedgerID, RoomID: room.ID, Name: "季付客", Active: true, MoveInDate: "2026-01-01"}).Error; err != nil {
		t.Fatal(err)
	}
	jan := newBillFromRoom(env.db, &room, "2026-01")
	if jan.CoverageStart != "2026-01" || jan.CoverageEnd != "2026-03" {
		t.Fatalf("锚点覆盖错误: %#v", jan)
	}
	if err := env.db.Create(jan).Error; err != nil {
		t.Fatal(err)
	}
	feb := newBillFromRoom(env.db, &room, "2026-02")
	if feb.CoverageStart != "2026-02" || feb.CoverageEnd != "2026-02" || feb.Rent != 0 {
		t.Fatalf("非锚点应按单月: %#v", feb)
	}
}

func TestBackfillBillCoverageUsesSingleMonthForZeroFixedFees(t *testing.T) {
	env := setupEnv(t)
	roomID := seedRentRoom(t, env, "OLD-COVER", 1000)
	old := Bill{LedgerID: env.personalLedger, RoomID: roomID, Period: "2026-02", RoomNo: "OLD-COVER", PayCycle: "annual"}
	if err := env.db.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	if err := backfillBillCoverage(env.db); err != nil {
		t.Fatal(err)
	}
	var got Bill
	if err := env.db.First(&got, old.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.CoverageStart != "2026-02" || got.CoverageEnd != "2026-02" {
		t.Fatalf("历史非锚点月覆盖错误: %#v", got)
	}
}
