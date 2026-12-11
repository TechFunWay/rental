package rental

import "testing"

func TestBusinessConfigFullBackupVersionGate(t *testing.T) {
	contains := func(version string) bool {
		for _, table := range fullBackupTablesForVersion(version) {
			if table == "rental_business_configs" {
				return true
			}
		}
		return false
	}
	if !contains("0.9.32") {
		t.Fatal("0.9.32 起全盘备份必须包含业务配置")
	}
	if contains("0.9.31") {
		t.Fatal("旧版本备份不应被要求包含尚未存在的业务配置表")
	}
}
