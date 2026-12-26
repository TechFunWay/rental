package database

import (
	"path/filepath"
	"testing"
	"time"
)

type wallClockTestRecord struct {
	ID         uint      `gorm:"primarykey"`
	HappenedAt time.Time `gorm:"index"`
	CreatedAt  time.Time
}

func TestSQLiteWallClockStorage(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "wallclock.db"))
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(&wallClockTestRecord{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	wantWallClock := time.Date(2026, 12, 26, 15, 43, 12, 987654321, time.Local)
	row := wallClockTestRecord{HappenedAt: wantWallClock}
	if err := db.Create(&row).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}

	var raw string
	if err := db.Raw("SELECT CAST(happened_at AS TEXT) FROM wall_clock_test_records WHERE id = ?", row.ID).Scan(&raw).Error; err != nil {
		t.Fatalf("read raw: %v", err)
	}
	if raw != "2026-12-26 15:43:12" {
		t.Fatalf("stored datetime = %q, want %q", raw, "2026-12-26 15:43:12")
	}
	var createdRaw string
	if err := db.Raw("SELECT CAST(created_at AS TEXT) FROM wall_clock_test_records WHERE id = ?", row.ID).Scan(&createdRaw).Error; err != nil {
		t.Fatalf("read created raw: %v", err)
	}
	if len(createdRaw) != len("2006-01-02 15:04:05") {
		t.Fatalf("stored created_at = %q, want standard wall-clock format", createdRaw)
	}

	var got wallClockTestRecord
	if err := db.First(&got, row.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	wantRead := time.Date(2026, 12, 26, 15, 43, 12, 0, time.Local)
	if !got.HappenedAt.Equal(wantRead) {
		t.Fatalf("read happened_at = %v, want %v", got.HappenedAt, wantRead)
	}

	// 查询参数同样走标准墙钟格式，能命中边界。
	var count int64
	if err := db.Model(&wallClockTestRecord{}).Where("happened_at >= ?", wantRead).Count(&count).Error; err != nil {
		t.Fatalf("range query: %v", err)
	}
	if count != 1 {
		t.Fatalf("range query count = %d, want 1", count)
	}

	// 兼容旧备份里的带时区后缀文本：读取仍是同一时刻。
	legacyInstant := time.Date(2026, 12, 26, 15, 43, 12, 123456000, time.FixedZone("CST", 8*3600))
	legacy := wallClockTestRecord{HappenedAt: legacyInstant}
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatalf("Create legacy holder: %v", err)
	}
	if err := db.Exec("UPDATE wall_clock_test_records SET happened_at = ? WHERE id = ?",
		"2026-12-26 15:43:12.123456+08:00", legacy.ID).Error; err != nil {
		t.Fatalf("write legacy value: %v", err)
	}
	var gotLegacy wallClockTestRecord
	if err := db.First(&gotLegacy, legacy.ID).Error; err != nil {
		t.Fatalf("read legacy: %v", err)
	}
	if !gotLegacy.HappenedAt.Equal(legacyInstant) {
		t.Fatalf("legacy read = %v, want instant %v", gotLegacy.HappenedAt, legacyInstant)
	}

	// Prepared statement 走驱动包装层的 Stmt 分支。
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("DB: %v", err)
	}
	stmt, err := sqlDB.Prepare("INSERT INTO wall_clock_test_records (happened_at, created_at) VALUES (?, ?)")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	defer stmt.Close()
	if _, err := stmt.Exec(wantWallClock, wantWallClock); err != nil {
		t.Fatalf("stmt Exec: %v", err)
	}
	var stmtRaw string
	if err := db.Raw("SELECT CAST(happened_at AS TEXT) FROM wall_clock_test_records WHERE id > ? ORDER BY id DESC LIMIT 1", legacy.ID).Scan(&stmtRaw).Error; err != nil {
		t.Fatalf("read stmt raw: %v", err)
	}
	if stmtRaw != "2026-12-26 15:43:12" {
		t.Fatalf("stmt stored datetime = %q, want %q", stmtRaw, "2026-12-26 15:43:12")
	}
}

func TestSQLiteWallClockZeroTime(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "zero.db"))
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(&wallClockTestRecord{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	row := wallClockTestRecord{}
	if err := db.Create(&row).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}
	var raw string
	if err := db.Raw("SELECT CAST(happened_at AS TEXT) FROM wall_clock_test_records WHERE id = ?", row.ID).Scan(&raw).Error; err != nil {
		t.Fatalf("read raw: %v", err)
	}
	if raw != sqliteZeroDateTime {
		t.Fatalf("zero stored = %q, want %q", raw, sqliteZeroDateTime)
	}
	var got wallClockTestRecord
	if err := db.First(&got, row.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if !got.HappenedAt.IsZero() {
		t.Fatalf("zero read = %v, want zero time", got.HappenedAt)
	}
}

func TestSQLiteWallClockLegacyOffsetRead(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "legacy-zone.db"))
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(&wallClockTestRecord{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	holder := wallClockTestRecord{HappenedAt: time.Now()}
	if err := db.Create(&holder).Error; err != nil {
		t.Fatalf("create holder: %v", err)
	}
	if err := db.Exec("UPDATE wall_clock_test_records SET happened_at = ? WHERE id = ?", "2026-12-26T15:43:12+08:00", holder.ID).Error; err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	var got wallClockTestRecord
	if err := db.First(&got, holder.ID).Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	want := time.Date(2026, 12, 26, 15, 43, 12, 0, time.FixedZone("CST", 8*3600))
	if !got.HappenedAt.Equal(want) {
		t.Fatalf("legacy ISO read = %v, want %v", got.HappenedAt, want)
	}
}
