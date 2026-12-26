package rental

import (
	"strings"
	"testing"
	"time"

	"smallgo/server/database"
)

func TestNormalizeSQLiteDateTimeText(t *testing.T) {
	origLocal := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	t.Cleanup(func() { time.Local = origLocal })

	cases := []struct {
		name        string
		raw         string
		want        string
		wantChanged bool
		wantErr     bool
	}{
		{name: "已标准", raw: "2026-12-26 15:43:12", want: "2026-12-26 15:43:12"},
		{name: "旧驱动带小数与时区", raw: "2026-12-26 15:43:12.123456+08:00", want: "2026-12-26 15:43:12", wantChanged: true},
		{name: "旧驱动整秒带时区", raw: "2026-08-06 10:30:00+08:00", want: "2026-08-06 10:30:00", wantChanged: true},
		{name: "UTC 旧值换本地", raw: "2026-12-26 07:43:12+00:00", want: "2026-12-26 15:43:12", wantChanged: true},
		{name: "ISO 带时区", raw: "2026-12-26T15:43:12+08:00", want: "2026-12-26 15:43:12", wantChanged: true},
		{name: "无时区小数", raw: "2026-12-26 15:43:12.123456", want: "2026-12-26 15:43:12", wantChanged: true},
		{name: "纯日期", raw: "2026-12-26", want: "2026-12-26 00:00:00", wantChanged: true},
		{name: "零值带时区", raw: "0001-01-01 00:00:00+00:00", want: "0001-01-01 00:00:00", wantChanged: true},
		{name: "无法识别", raw: "not-a-date", wantErr: true},
		{name: "非法日期", raw: "2026-02-31 10:00:00", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed, err := normalizeSQLiteDateTimeText(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("normalize(%q) err = nil, got %q", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalize(%q): %v", tc.raw, err)
			}
			if got != tc.want || changed != tc.wantChanged {
				t.Fatalf("normalize(%q) = %q changed=%v, want %q changed=%v", tc.raw, got, changed, tc.want, tc.wantChanged)
			}
		})
	}
}

func TestNormalizeDateTimeStorageMigratesLegacyAndIsIdempotent(t *testing.T) {
	origLocal := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	t.Cleanup(func() { time.Local = origLocal })

	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "DT01", 1000, 0, 0)
	oldValue := "2026-12-26 15:43:12.123456+08:00"
	legacy := time.Date(2026, 12, 26, 15, 43, 12, 0, time.FixedZone("CST", 8*3600))
	if err := env.db.Exec("UPDATE rooms SET created_at = ? WHERE id = ?", oldValue, room.ID).Error; err != nil {
		t.Fatalf("set legacy rooms.created_at: %v", err)
	}
	if err := env.db.Exec("UPDATE users SET updated_at = ? WHERE id = ?", "2026-12-26 07:43:12+00:00", env.adminID).Error; err != nil {
		t.Fatalf("set legacy users.updated_at: %v", err)
	}
	var before string
	if err := env.db.Raw("SELECT CAST(created_at AS TEXT) FROM rooms WHERE id = ?", room.ID).Scan(&before).Error; err != nil {
		t.Fatalf("read legacy raw: %v", err)
	}
	if before != oldValue {
		t.Fatalf("legacy seed = %q, want %q", before, oldValue)
	}

	if err := normalizeDateTimeStorage(env.db); err != nil {
		t.Fatalf("normalizeDateTimeStorage: %v", err)
	}
	var gotRoomRaw, gotUserRaw string
	if err := env.db.Raw("SELECT CAST(created_at AS TEXT) FROM rooms WHERE id = ?", room.ID).Scan(&gotRoomRaw).Error; err != nil {
		t.Fatalf("read normalized room: %v", err)
	}
	if gotRoomRaw != "2026-12-26 15:43:12" {
		t.Fatalf("room created_at = %q, want 2026-12-26 15:43:12", gotRoomRaw)
	}
	if err := env.db.Raw("SELECT CAST(updated_at AS TEXT) FROM users WHERE id = ?", env.adminID).Scan(&gotUserRaw).Error; err != nil {
		t.Fatalf("read normalized user: %v", err)
	}
	if gotUserRaw != "2026-12-26 15:43:12" {
		t.Fatalf("user updated_at = %q, want 2026-12-26 15:43:12", gotUserRaw)
	}
	var got Room
	if err := env.db.First(&got, room.ID).Error; err != nil {
		t.Fatalf("reload room: %v", err)
	}
	if !got.CreatedAt.Equal(legacy) {
		t.Fatalf("reloaded created_at = %v, want instant %v", got.CreatedAt, legacy)
	}
	if got.CreatedAt.Location() != time.Local {
		t.Fatalf("reloaded created_at location = %v, want local", got.CreatedAt.Location())
	}
	// 幂等：再执行一次不应报错也不改变已标准化的值。
	if err := normalizeDateTimeStorage(env.db); err != nil {
		t.Fatalf("second normalizeDateTimeStorage: %v", err)
	}
	var again string
	env.db.Raw("SELECT CAST(created_at AS TEXT) FROM rooms WHERE id = ?", room.ID).Scan(&again)
	if again != gotRoomRaw {
		t.Fatalf("idempotent run changed value: %q -> %q", gotRoomRaw, again)
	}
}

func TestNormalizeDateTimeStorageFailsClosedAndRollsBack(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "DT02", 1000, 0, 0)
	oldRoom := "2026-12-26 15:43:12.123456+08:00"
	if err := env.db.Exec("UPDATE rooms SET created_at = ? WHERE id = ?", oldRoom, room.ID).Error; err != nil {
		t.Fatalf("seed legacy room: %v", err)
	}
	if err := env.db.Exec("UPDATE users SET created_at = ? WHERE id = ?", "bad-date-value", env.adminID).Error; err != nil {
		t.Fatalf("seed invalid user: %v", err)
	}
	upgrade := rentalUpgradeForTest(t, "0.16.0")
	err := database.RunUpgrades(env.db, "0.16.0", []database.Upgrade{upgrade})
	if err == nil || !strings.Contains(err.Error(), "users.created_at") || !strings.Contains(err.Error(), "bad-date-value") {
		t.Fatalf("RunUpgrades error = %v, want users.created_at bad-date-value", err)
	}
	var afterRoom string
	env.db.Raw("SELECT CAST(created_at AS TEXT) FROM rooms WHERE id = ?", room.ID).Scan(&afterRoom)
	if afterRoom != oldRoom {
		t.Fatalf("failed upgrade must rollback, rooms.created_at = %q, want %q", afterRoom, oldRoom)
	}
	var records int64
	env.db.Model(&database.UpgradeRecord{}).Where("version = ?", "0.16.0").Count(&records)
	if records != 0 {
		t.Fatalf("failed upgrade recorded %d rows, want 0", records)
	}

	// 修复坏值后可正常重试，记录只写一次。
	if err := env.db.Exec("UPDATE users SET created_at = ? WHERE id = ?", oldRoom, env.adminID).Error; err != nil {
		t.Fatalf("fix invalid user: %v", err)
	}
	if err := database.RunUpgrades(env.db, "0.16.0", []database.Upgrade{upgrade}); err != nil {
		t.Fatalf("retry RunUpgrades: %v", err)
	}
	env.db.Model(&database.UpgradeRecord{}).Where("version = ?", "0.16.0").Count(&records)
	if records != 1 {
		t.Fatalf("successful upgrade records = %d, want 1", records)
	}
	env.db.Raw("SELECT CAST(created_at AS TEXT) FROM rooms WHERE id = ?", room.ID).Scan(&afterRoom)
	if afterRoom != "2026-12-26 15:43:12" {
		t.Fatalf("retried rooms.created_at = %q, want 2026-12-26 15:43:12", afterRoom)
	}
}
