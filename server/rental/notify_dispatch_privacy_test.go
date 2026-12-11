package rental

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"smallgo/server/database"
	"smallgo/server/notify"
)

func TestPaymentNoticeLedgerIDsRequiresPerLedgerPermission(t *testing.T) {
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "notify-scope-owner")
	user := database.User{Username: "notify-scope-user", Password: "x", Role: "user", Status: UserStatusActive}
	if err := env.db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}

	billsLedger := createSharedLedger(t, env, owner.token, "可见账单")
	paymentsLedger := createSharedLedger(t, env, owner.token, "可见收款")
	blockedLedger := createSharedLedger(t, env, owner.token, "不可见账单收款")
	pendingLedger := createSharedLedger(t, env, owner.token, "待接受邀请")
	addActiveMember(t, env, billsLedger, user.ID, ModulePerms{ModuleBills: PermView})
	addActiveMember(t, env, paymentsLedger, user.ID, ModulePerms{ModulePayments: PermView})
	addActiveMember(t, env, blockedLedger, user.ID, ModulePerms{ModuleAnalytics: PermView})
	pendingPerms, err := marshalPerms(ModulePerms{ModuleBills: PermView})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.db.Create(&LedgerMember{
		LedgerID: pendingLedger, UserID: user.ID, Role: MemberRoleMember,
		Status: MemberStatusPending, Perms: pendingPerms,
	}).Error; err != nil {
		t.Fatal(err)
	}

	ids, err := paymentNoticeLedgerIDs(env.db, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || !containsLedger(ids, billsLedger) || !containsLedger(ids, paymentsLedger) {
		t.Fatalf("notice ledger ids = %v, want only bills/payments ledgers", ids)
	}

	noPermissionUser := database.User{Username: "notify-no-permission", Password: "x", Role: "user", Status: UserStatusActive}
	if err := env.db.Create(&noPermissionUser).Error; err != nil {
		t.Fatal(err)
	}
	addActiveMember(t, env, blockedLedger, noPermissionUser.ID, ModulePerms{ModuleAnalytics: PermView})
	ids, err = paymentNoticeLedgerIDs(env.db, noPermissionUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 0 {
		t.Fatalf("notice ledger ids without bills/payments permission = %v, want empty", ids)
	}
}

// TestDispatchPaymentNoticesFiltersLedgersByModule 确保推送范围按每个台账的
// bills/payments 权限收窄：A 有账单权、D 有收款权，B 无账单/收款权、C 只有
// 统计权。B 的欠缴不能因为 A 的账单权限并集而被推出去，C 也完全不应进入汇总。
func TestDispatchPaymentNoticesFiltersLedgersByModule(t *testing.T) {
	t.Setenv("SMS_WEBHOOK_URL", "")
	t.Setenv("SMS_WEBHOOK_TOKEN", "")
	env := setupEnv(t)
	owner := newPersonalLedger(t, env, "notify-owner")
	recipient := newPersonalLedger(t, env, "notify-recipient")

	billsLedger := createSharedLedger(t, env, owner.token, "账单台账")
	blockedLedger := createSharedLedger(t, env, owner.token, "无账单收款权台账")
	analyticsLedger := createSharedLedger(t, env, owner.token, "统计台账")
	paymentsLedger := createSharedLedger(t, env, owner.token, "收款台账")
	addActiveMember(t, env, billsLedger, recipient.userID, ModulePerms{ModuleBills: PermView})
	addActiveMember(t, env, blockedLedger, recipient.userID, ModulePerms{ModuleRooms: PermView})
	addActiveMember(t, env, analyticsLedger, recipient.userID, ModulePerms{ModuleAnalytics: PermView})
	addActiveMember(t, env, paymentsLedger, recipient.userID, ModulePerms{ModulePayments: PermView})

	seedNotifyDueRoom := func(ledgerID uint, roomNo, tenantName string) {
		t.Helper()
		room := Room{UserID: owner.userID, LedgerID: ledgerID, RoomNo: roomNo, DefaultRent: 1000}
		if err := env.db.Create(&room).Error; err != nil {
			t.Fatal(err)
		}
		tenant := Tenant{
			UserID: owner.userID, LedgerID: ledgerID, RoomID: room.ID, Name: tenantName, Active: true,
			PayCycle: payCycleMonthly, PayDay: 1, RemindDays: 3,
		}
		if err := env.db.Create(&tenant).Error; err != nil {
			t.Fatal(err)
		}
	}
	seedNotifyDueRoom(billsLedger, "A-ROOM", "甲")
	seedNotifyDueRoom(blockedLedger, "B-ROOM", "乙")
	seedNotifyDueRoom(analyticsLedger, "C-ROOM", "丙")
	seedNotifyDueRoom(paymentsLedger, "D-ROOM", "丁")

	requests := make(chan []byte, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- body
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	if w := env.do(http.MethodPost, "/api/rental/notify/provider/sms", map[string]string{
		"webhook_url": server.URL,
	}); w.Code != http.StatusOK {
		t.Fatalf("configure sms: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(env.r, http.MethodPut, "/api/rental/notify/bind/sms", recipient.token, map[string]string{
		"target": "13800000000",
	}); w.Code != http.StatusOK {
		t.Fatalf("bind sms: %d %s", w.Code, w.Body.String())
	}

	dispatchPaymentNotices(env.db)

	var raw []byte
	select {
	case raw = <-requests:
	case <-time.After(2 * time.Second):
		t.Fatal("dispatch did not send the permitted ledger reminder")
	}
	var payload struct {
		Phone string `json:"phone"`
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode sms payload %q: %v", raw, err)
	}
	if payload.Phone != "13800000000" || payload.Title != "缴费提醒" {
		t.Fatalf("sms payload = %+v", payload)
	}
	for _, permitted := range []string{"A-ROOM", "甲", "D-ROOM", "丁"} {
		if !strings.Contains(payload.Body, permitted) {
			t.Fatalf("permitted ledger item %q missing from digest: %s", permitted, payload.Body)
		}
	}
	for _, leaked := range []string{"B-ROOM", "乙", "C-ROOM", "丙"} {
		if strings.Contains(payload.Body, leaked) {
			t.Fatalf("digest leaked unauthorized ledger item %q: %s", leaked, payload.Body)
		}
	}

	var logs []notify.NotifyLog
	if err := env.db.Where("user_id = ?", recipient.userID).Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 || logs[0].Channel != notify.ChannelSMS {
		t.Fatalf("notify logs = %+v, want one sms digest", logs)
	}
}
