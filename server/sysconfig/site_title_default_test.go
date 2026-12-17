package sysconfig

import "testing"

// 默认站名必须是中文，不能把内部应用名 version.AppName（rental）显示到页面标题。
func TestSiteTitleDefaultIsChinese(t *testing.T) {
	db := setupTestDB(t)
	if err := InitDefaultConfigs(db); err != nil {
		t.Fatalf("init defaults: %v", err)
	}
	v, err := GetConfig(db, "site_title", 0)
	if err != nil {
		t.Fatalf("get site_title: %v", err)
	}
	if v != "租房管理" {
		t.Fatalf("site_title 默认值 = %q, want 租房管理", v)
	}
}
