package rental

import (
	"testing"

	"smallgo/server/database"
)

func TestReceiptIssuerBeforeCreateSnapshotsActorAndRoom(t *testing.T) {
	env := setupEnv(t)

	var actor database.User
	if err := env.db.First(&actor, env.adminID).Error; err != nil {
		t.Fatal(err)
	}
	actor.DisplayName = "张三"
	if err := env.db.Model(&actor).Update("display_name", actor.DisplayName).Error; err != nil {
		t.Fatal(err)
	}

	room := Room{
		UserID: actor.ID, LedgerID: env.personalLedger,
		Community: "春江花园", Building: "3栋", Unit: "2单元", Floor: "6", RoomNo: "602",
	}
	if err := env.db.Create(&room).Error; err != nil {
		t.Fatal(err)
	}

	bill := Bill{UserID: actor.ID, RoomID: room.ID, LedgerID: env.personalLedger, Period: "2026-12", RoomNo: room.RoomNo}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}
	if bill.IssuerName != "张三" {
		t.Fatalf("issuer snapshot = %q, want 张三", bill.IssuerName)
	}
	if bill.RoomLabel != "春江花园 3栋 2单元 6层 602" {
		t.Fatalf("room snapshot = %q", bill.RoomLabel)
	}

	// 账号与房源后续变化，以及账单更新，都不能改写历史快照。
	if err := env.db.Model(&actor).Update("display_name", "张三丰").Error; err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&room).Update("community", "新小区").Error; err != nil {
		t.Fatal(err)
	}
	bill.Remark = "只改备注"
	if err := env.db.Save(&bill).Error; err != nil {
		t.Fatal(err)
	}
	var reloaded Bill
	if err := env.db.First(&reloaded, bill.ID).Error; err != nil {
		t.Fatal(err)
	}
	if reloaded.IssuerName != "张三" || reloaded.RoomLabel != "春江花园 3栋 2单元 6层 602" {
		t.Fatalf("historical snapshots changed: issuer=%q room=%q", reloaded.IssuerName, reloaded.RoomLabel)
	}
}

func TestReceiptIssuerBeforeCreateFallbacksAndPreservesExplicitValues(t *testing.T) {
	env := setupEnv(t)

	var actor database.User
	if err := env.db.First(&actor, env.adminID).Error; err != nil {
		t.Fatal(err)
	}
	actor.DisplayName = ""
	if err := env.db.Model(&actor).Update("display_name", "").Error; err != nil {
		t.Fatal(err)
	}

	fallback := Bill{UserID: actor.ID, Period: "2026-11", RoomNo: "101"}
	if err := env.db.Create(&fallback).Error; err != nil {
		t.Fatal(err)
	}
	if fallback.IssuerName != actor.Username {
		t.Fatalf("empty display name should fall back to username, got %q", fallback.IssuerName)
	}

	auto := Bill{Period: "2026-10", RoomNo: "102"}
	if err := env.db.Create(&auto).Error; err != nil {
		t.Fatal(err)
	}
	if auto.IssuerName != "系统自动开单" {
		t.Fatalf("system issuer = %q", auto.IssuerName)
	}

	explicit := Bill{UserID: actor.ID, Period: "2026-09", RoomNo: "103", IssuerName: "指定开单人", RoomLabel: "指定位置"}
	if err := env.db.Create(&explicit).Error; err != nil {
		t.Fatal(err)
	}
	if explicit.IssuerName != "指定开单人" || explicit.RoomLabel != "指定位置" {
		t.Fatalf("explicit snapshots overwritten: issuer=%q room=%q", explicit.IssuerName, explicit.RoomLabel)
	}
}
