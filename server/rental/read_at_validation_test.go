package rental

// 抄表时间只能在今天及以前：未来日期一定是误填，手工录入/修改、抄表开票、
// 导入预览与自定义表读数接口都必须拦住，避免“今天才 12 月 26 日却出现 12 月 28 日”。

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestReadAtRejectsFutureDateAcrossEntries(t *testing.T) {
	env := setupEnv(t)
	room := seedBillRequestRoom(t, env, "FUTURE1", 1000, 20, 30)
	today := time.Now().Format("2006-01-02")
	tomorrow := time.Now().AddDate(0, 0, 1).Format("2006-01-02")

	// 1. 抄表台账保存（录入/修改共用）
	body := map[string]interface{}{
		"room_id": room.ID, "period": "2026-10",
		"water": 100, "elec": 200, "gas": 30, "read_at": tomorrow,
	}
	w := env.do(http.MethodPost, "/api/rental/meter-records", body)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "抄表时间不能晚于今天") {
		t.Fatalf("台账保存未来日期 = %d %s, want 400 不能晚于今天", w.Code, w.Body.String())
	}
	body["read_at"] = today
	if w := env.do(http.MethodPost, "/api/rental/meter-records", body); w.Code != http.StatusOK {
		t.Fatalf("台账保存今天 = %d %s, want 200", w.Code, w.Body.String())
	}

	// 2. 抄表开票创建账单
	w = env.do(http.MethodPost, "/api/rental/bills", map[string]interface{}{
		"room_id": room.ID, "period": "2026-11", "read_at": tomorrow,
	})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "抄表时间不能晚于今天") {
		t.Fatalf("开票未来日期 = %d %s, want 400 不能晚于今天", w.Code, w.Body.String())
	}

	// 3. 导入并开票预览：未来日期行应被标错，不进入可开票行
	raw := fanMeterImportCSV(*room, "2026-12", tomorrow)
	pw := doMeterImportMultipart(env, "/api/rental/meter-import/preview", "2026-12", raw)
	if pw.Code != http.StatusOK {
		t.Fatalf("导入预览应返回结果页: %d %s", pw.Code, pw.Body.String())
	}
	if !strings.Contains(pw.Body.String(), "抄表时间不能晚于今天") {
		t.Fatalf("导入并开票预览没有拦未来抄表时间: %s", pw.Body.String())
	}

	// 4. 自定义表读数
	meterID := createCustomMeter(t, env, map[string]interface{}{
		"name": "未来日期测试表", "unit": "度", "price": 1, "room_id": room.ID,
	})
	cw := env.do(http.MethodPost, "/api/rental/custom-meter-readings", map[string]interface{}{
		"meter_id": meterID, "period": "2026-10", "now": 10, "read_at": tomorrow,
	})
	if cw.Code != http.StatusBadRequest || !strings.Contains(cw.Body.String(), "抄表时间不能晚于今天") {
		t.Fatalf("自定义表未来日期 = %d %s, want 400 不能晚于今天", cw.Code, cw.Body.String())
	}

	// 5. 抄表记录导入预览（灵活导入）：未来日期行标错且不可提交
	flexRoom := seedMeterRecordImportRoom(t, env, env.adminID, env.personalLedger, Room{
		Community: "未来小区", Building: "1栋", Unit: "1单元", RoomNo: "FUT101",
	})
	rawRecords := meterRecordImportTestCSV([][]string{
		{"小区", "房号", "账期", "水表读数", "电表读数", "抄表时间"},
		{"未来小区", "FUT101", "2026-12", "12.5", "88.8", tomorrow},
	})
	iw := doMeterRecordImportMultipart(env, env.token, env.personalLedger,
		"/api/rental/meter-records/import/preview", "2026-12", "未来日期.csv", rawRecords)
	if iw.Code != http.StatusOK {
		t.Fatalf("抄表记录导入预览 = %d %s", iw.Code, iw.Body.String())
	}
	preview := meterRecordImportPreviewData(t, iw)
	summary := preview["summary"].(map[string]interface{})
	if num(summary["invalid"]) != 1 || num(summary["valid"]) != 0 {
		t.Fatalf("未来日期导入预览 summary=%#v rows=%v", summary, preview["rows"])
	}
	if !strings.Contains(iw.Body.String(), "抄表时间不能晚于今天") {
		t.Fatalf("抄表记录导入预览未提示不能晚于今天: %s", iw.Body.String())
	}
	_ = flexRoom
	t.Logf("read_at tomorrow=%s today=%s rejected=%s", tomorrow, today, fmt.Sprint(cw.Code))
}
