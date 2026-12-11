package rental

import (
	"errors"
	"strings"
	"testing"

	"smallgo/server/database"

	"gorm.io/gorm"
)

func injectMigrationProbeFailure(t *testing.T, db *gorm.DB, sqlFragment string) func() {
	t.Helper()
	const callbackName = "test:inject_migration_probe_failure"
	if err := db.Callback().Row().Before("gorm:row").Register(callbackName, func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), sqlFragment) {
			tx.AddError(errors.New("injected migration probe failure"))
		}
	}); err != nil {
		t.Fatalf("register probe failure callback: %v", err)
	}
	return func() {
		_ = db.Callback().Row().Remove(callbackName)
	}
}

func rentalUpgradeForTest(t *testing.T, version string) database.Upgrade {
	t.Helper()
	for _, upgrade := range database.Upgrades {
		if upgrade.Version == version {
			return upgrade
		}
	}
	t.Fatalf("rental upgrade %s is not registered", version)
	return database.Upgrade{}
}

func TestMigrationSchemaProbesOnlyTreatExplicitAbsenceAsMissing(t *testing.T) {
	env := setupEnv(t)
	if exists, err := tableExistsChecked(env.db, "definitely_missing_table"); err != nil || exists {
		t.Fatalf("missing table probe = %v, %v; want false, nil", exists, err)
	}
	if exists, err := columnExistsChecked(env.db, "bills", "definitely_missing_column"); err != nil || exists {
		t.Fatalf("missing column probe = %v, %v; want false, nil", exists, err)
	}
	if exists, err := columnExistsChecked(env.db, "definitely_missing_table", "id"); err != nil || exists {
		t.Fatalf("missing table column probe = %v, %v; want false, nil", exists, err)
	}
	if ready, err := migrationSchemaReady(env.db, schemaProbe{table: "definitely_missing_table"}); err != nil || ready {
		t.Fatalf("missing schema probe = %v, %v; want false, nil", ready, err)
	}
}

func TestMigrationSchemaProbesPropagateQueryFailures(t *testing.T) {
	env := setupEnv(t)
	t.Run("sqlite_master", func(t *testing.T) {
		restore := injectMigrationProbeFailure(t, env.db, "sqlite_master")
		exists, err := tableExistsChecked(env.db, "bills")
		restore()
		if err == nil || !strings.Contains(err.Error(), "injected migration probe failure") {
			t.Fatalf("table probe error = %v, want injected failure", err)
		}
		if exists {
			t.Fatal("failed table probe must not report existence")
		}
	})
	t.Run("pragma", func(t *testing.T) {
		restore := injectMigrationProbeFailure(t, env.db, "pragma_table_info")
		exists, err := columnExistsChecked(env.db, "bills", "tenant_id")
		restore()
		if err == nil || !strings.Contains(err.Error(), "injected migration probe failure") {
			t.Fatalf("column probe error = %v, want injected failure", err)
		}
		if exists {
			t.Fatal("failed column probe must not report existence")
		}
	})
}

func TestTenantBillingAndPaymentRequestUpgradesFailClosedOnProbeErrors(t *testing.T) {
	for _, version := range []string{"0.9.13", "0.9.14", "0.9.31"} {
		for _, probe := range []struct {
			name     string
			fragment string
		}{
			{name: "sqlite_master", fragment: "sqlite_master"},
			{name: "pragma", fragment: "pragma_table_info"},
		} {
			t.Run(version+"/"+probe.name, func(t *testing.T) {
				env := setupEnv(t)
				upgrade := rentalUpgradeForTest(t, version)
				if version == "0.9.31" && !upgrade.NoTx {
					t.Fatal("0.9.31 regression must exercise the NoTx upgrade path")
				}

				restore := injectMigrationProbeFailure(t, env.db, probe.fragment)
				err := database.RunUpgrades(env.db, version, []database.Upgrade{upgrade})
				restore()
				if err == nil || !strings.Contains(err.Error(), "injected migration probe failure") {
					t.Fatalf("upgrade error = %v, want injected probe failure", err)
				}

				var records int64
				if err := env.db.Model(&database.UpgradeRecord{}).Where("version = ?", version).Count(&records).Error; err != nil {
					t.Fatal(err)
				}
				if records != 0 {
					t.Fatalf("failed %s upgrade records = %d, want 0", version, records)
				}

				// 探测恢复后必须可重试并成功；再次直接执行迁移仍保持幂等。
				if err := database.RunUpgrades(env.db, version, []database.Upgrade{upgrade}); err != nil {
					t.Fatalf("retry %s upgrade: %v", version, err)
				}
				if err := upgrade.Upgrade(env.db); err != nil {
					t.Fatalf("repeat %s upgrade: %v", version, err)
				}
				if err := env.db.Model(&database.UpgradeRecord{}).Where("version = ?", version).Count(&records).Error; err != nil {
					t.Fatal(err)
				}
				if records != 1 {
					t.Fatalf("successful %s upgrade records = %d, want 1", version, records)
				}
			})
		}
	}
}
