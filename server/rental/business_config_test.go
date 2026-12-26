package rental

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"smallgo/server/database"
	"smallgo/server/user"
)

func TestNormalizeBusinessConfigInputTypes(t *testing.T) {
	choices := json.RawMessage(`{"options":[{"label":"甲","value":"a"},{"label":"乙","value":"b"}]}`)
	longText, _ := json.Marshal(strings.Repeat("x", businessConfigTextMaxBytes+1))
	longJSON := json.RawMessage(`{"mode":"dynamic","fields":[],"padding":"` + strings.Repeat("x", businessConfigJSONMaxBytes) + `"}`)

	cases := []struct {
		name      string
		key       string
		typ       string
		options   json.RawMessage
		value     json.RawMessage
		wantValue string
		wantErr   string
	}{
		{name: "text preserves raw string", key: "text_value", typ: businessConfigTypeText, value: json.RawMessage(`"  hello  "`), wantValue: "  hello  "},
		{name: "switch true", key: "switch_value", typ: businessConfigTypeSwitch, value: json.RawMessage(`true`), wantValue: "true"},
		{name: "switch false", key: "switch_value", typ: businessConfigTypeSwitch, value: json.RawMessage(`false`), wantValue: "false"},
		{name: "switch rejects string", key: "switch_value", typ: businessConfigTypeSwitch, value: json.RawMessage(`"true"`), wantErr: "必须是布尔值"},
		{name: "radio valid", key: "radio_value", typ: businessConfigTypeRadio, options: choices, value: json.RawMessage(`"a"`), wantValue: "a"},
		{name: "radio rejects unknown", key: "radio_value", typ: businessConfigTypeRadio, options: choices, value: json.RawMessage(`"c"`), wantErr: "不在 options"},
		{name: "radio requires string", key: "radio_value", typ: businessConfigTypeRadio, options: choices, value: json.RawMessage(`1`), wantErr: "必须是字符串"},
		{name: "multiselect valid", key: "multi_value", typ: businessConfigTypeMultiselect, options: choices, value: json.RawMessage(`["a","b"]`), wantValue: `["a","b"]`},
		{name: "multiselect empty valid", key: "multi_value", typ: businessConfigTypeMultiselect, options: choices, value: json.RawMessage(`[]`), wantValue: `[]`},
		{name: "multiselect rejects unknown", key: "multi_value", typ: businessConfigTypeMultiselect, options: choices, value: json.RawMessage(`["a","c"]`), wantErr: "不在 options"},
		{name: "multiselect rejects scalar", key: "multi_value", typ: businessConfigTypeMultiselect, options: choices, value: json.RawMessage(`"a"`), wantErr: "必须是数组"},
		{name: "json dynamic object", key: "json_value", typ: businessConfigTypeJSON, options: json.RawMessage(`{"mode":"dynamic","fields":[]}`), value: json.RawMessage(`{"anything":[1,true]}`), wantValue: `{"anything":[1,true]}`},
		{name: "json rejects array", key: "json_value", typ: businessConfigTypeJSON, options: json.RawMessage(`{"mode":"dynamic","fields":[]}`), value: json.RawMessage(`[]`), wantErr: "必须是对象"},
		{name: "invalid key", key: "Bad-Key", typ: businessConfigTypeText, value: json.RawMessage(`"x"`), wantErr: "key 必须匹配"},
		{name: "unknown type", key: "unknown_value", typ: "date", value: json.RawMessage(`"x"`), wantErr: "不支持的业务配置类型"},
		{name: "text size limit", key: "text_value", typ: businessConfigTypeText, value: longText, wantErr: "文本值大小不能超过"},
		{name: "json size limit", key: "json_value", typ: businessConfigTypeJSON, options: json.RawMessage(`{"mode":"dynamic","fields":[]}`), value: longJSON, wantErr: "JSON 值大小不能超过"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := normalizeBusinessConfigInput(tc.key, tc.typ, tc.options, tc.value)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalize: %v", err)
			}
			if got != tc.wantValue {
				t.Fatalf("value = %q, want %q", got, tc.wantValue)
			}
		})
	}
}

func TestNormalizeBusinessConfigJSONModesAndReadonly(t *testing.T) {
	fixedOptions := json.RawMessage(`{"mode":"fixed","fields":[{"key":"title","label":"标题","type":"text","default":"x"},{"key":"count","label":"数量","type":"number","default":1},{"key":"enabled","label":"启用","type":"switch","default":true},{"key":"choice","label":"选择","type":"radio","options":[{"label":"甲","value":"a"}],"default":"a"},{"key":"locked","label":"锁定","type":"number","default":2,"readonly":true}]}`)
	hybridOptions := json.RawMessage(strings.Replace(string(fixedOptions), `"mode":"fixed"`, `"mode":"hybrid"`, 1))

	cases := []struct {
		name    string
		options json.RawMessage
		value   json.RawMessage
		wantErr string
	}{
		{name: "fixed exact keys", options: fixedOptions, value: json.RawMessage(`{"title":"ok","count":3,"enabled":false,"choice":"a","locked":2}`)},
		{name: "fixed missing key", options: fixedOptions, value: json.RawMessage(`{"title":"ok","count":3,"enabled":false,"choice":"a"}`), wantErr: "缺少固定字段"},
		{name: "fixed extra key", options: fixedOptions, value: json.RawMessage(`{"title":"ok","count":3,"enabled":false,"choice":"a","locked":2,"extra":1}`), wantErr: "未声明字段"},
		{name: "fixed readonly mismatch", options: fixedOptions, value: json.RawMessage(`{"title":"ok","count":3,"enabled":false,"choice":"a","locked":3}`), wantErr: "只读字段"},
		{name: "fixed field type mismatch", options: fixedOptions, value: json.RawMessage(`{"title":"ok","count":"3","enabled":false,"choice":"a","locked":2}`), wantErr: "必须是数字"},
		{name: "hybrid allows extra", options: hybridOptions, value: json.RawMessage(`{"title":"ok","count":3,"enabled":false,"choice":"a","locked":2,"extra":{"x":1}}`)},
		{name: "hybrid rejects chinese dynamic key", options: hybridOptions, value: json.RawMessage(`{"title":"ok","count":3,"enabled":false,"choice":"a","locked":2,"中文":1}`), wantErr: "hybrid 动态键"},
		{name: "hybrid rejects uppercase dynamic key", options: hybridOptions, value: json.RawMessage(`{"title":"ok","count":3,"enabled":false,"choice":"a","locked":2,"Extra":1}`), wantErr: "hybrid 动态键"},
		{name: "hybrid rejects hyphen dynamic key", options: hybridOptions, value: json.RawMessage(`{"title":"ok","count":3,"enabled":false,"choice":"a","locked":2,"extra-key":1}`), wantErr: "hybrid 动态键"},
		{name: "hybrid still requires fixed", options: hybridOptions, value: json.RawMessage(`{"title":"ok","count":3,"enabled":false,"choice":"a","extra":1}`), wantErr: "缺少固定字段"},
		{name: "dynamic arbitrary object", options: json.RawMessage(`{"mode":"dynamic","fields":[]}`), value: json.RawMessage(`{"any":"shape","nested":[1,2,3]}`)},
		{name: "dynamic rejects array", options: json.RawMessage(`{"mode":"dynamic","fields":[]}`), value: json.RawMessage(`[1,2,3]`), wantErr: "必须是对象"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := normalizeBusinessConfigInput("json_value", businessConfigTypeJSON, tc.options, tc.value)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalize: %v", err)
			}
		})
	}
}

func TestBusinessConfigSeedUpgradeIsIdempotent(t *testing.T) {
	env := setupEnv(t)
	upgrade := rentalUpgradeForTest(t, "0.9.32")
	if err := database.RunUpgrades(env.db, "0.9.32", []database.Upgrade{upgrade}); err != nil {
		t.Fatalf("run seed upgrade: %v", err)
	}
	if err := database.RunUpgrades(env.db, "0.9.32", []database.Upgrade{upgrade}); err != nil {
		t.Fatalf("repeat seed upgrade: %v", err)
	}

	var rows int64
	if err := env.db.Model(&BusinessConfig{}).Where("`key` = ?", meterDisplayBusinessConfigKey).Count(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("seed rows = %d, want 1", rows)
	}
	var records int64
	if err := env.db.Model(&database.UpgradeRecord{}).Where("version = ?", "0.9.32").Count(&records).Error; err != nil {
		t.Fatal(err)
	}
	if records != 1 {
		t.Fatalf("upgrade records = %d, want 1", records)
	}

	var seeded BusinessConfig
	if err := env.db.Where("`key` = ?", meterDisplayBusinessConfigKey).First(&seeded).Error; err != nil {
		t.Fatal(err)
	}
	if seeded.Name != defaultMeterDisplayBusinessConfigName || seeded.Description != defaultMeterDisplayBusinessConfigDescription || seeded.Type != businessConfigTypeJSON || !seeded.Enabled {
		t.Fatalf("unexpected seed metadata: %#v", seeded)
	}
	var value map[string]interface{}
	if err := json.Unmarshal([]byte(seeded.Value), &value); err != nil {
		t.Fatal(err)
	}
	if value["show_unit"] != true || value["water_decimals"] != float64(2) || value["electric_decimals"] != float64(2) || value["gas_decimals"] != float64(2) || value["amount_decimals"] != float64(2) {
		t.Fatalf("unexpected seed value: %#v", value)
	}
	var options businessConfigJSONOptions
	if err := json.Unmarshal([]byte(seeded.Options), &options); err != nil {
		t.Fatal(err)
	}
	if options.Mode != businessConfigJSONModeFixed || len(options.Fields) != 5 || options.Fields[4].Readonly || len(options.Fields[4].Options) != 3 {
		t.Fatalf("unexpected seed options: %#v", options)
	}

	if err := env.db.Model(&BusinessConfig{}).Where("id = ?", seeded.ID).
		Updates(map[string]interface{}{"name": "管理员自定义", "description": "旧说明", "value": `{"show_unit":false,"water_decimals":0,"electric_decimals":1,"gas_decimals":2,"amount_decimals":1}`}).Error; err != nil {
		t.Fatal(err)
	}
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatalf("repeat direct seed: %v", err)
	}
	var preserved BusinessConfig
	if err := env.db.First(&preserved, seeded.ID).Error; err != nil {
		t.Fatal(err)
	}
	if preserved.Name != defaultMeterDisplayBusinessConfigName || preserved.Description != defaultMeterDisplayBusinessConfigDescription || !strings.Contains(preserved.Value, `"water_decimals":0`) || !strings.Contains(preserved.Value, `"amount_decimals":1`) {
		t.Fatalf("seed did not preserve values while upgrading metadata: %#v", preserved)
	}
}

func TestBusinessConfigSeedMigratesLegacyReadingDecimals(t *testing.T) {
	env := setupEnv(t)
	legacyOptions := `{"mode":"fixed","fields":[{"key":"show_unit","label":"读数后显示单位","type":"switch","default":true},{"key":"reading_decimals","label":"读数小数位","type":"radio","options":[{"label":"0","value":"0"},{"label":"1","value":"1"},{"label":"2","value":"2"}],"default":2},{"key":"amount_decimals","label":"金额小数位","type":"radio","options":[{"label":"2","value":"2"}],"default":2,"readonly":true}]}`
	legacy := BusinessConfig{
		Name:        "管理员旧配置",
		Key:         meterDisplayBusinessConfigKey,
		Type:        businessConfigTypeJSON,
		Value:       `{"show_unit":false,"reading_decimals":1,"amount_decimals":2}`,
		Options:     legacyOptions,
		Description: "保留描述",
		Enabled:     false,
		Sort:        9,
	}
	if err := env.db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatalf("migrate legacy config: %v", err)
	}
	var migrated BusinessConfig
	if err := env.db.First(&migrated, legacy.ID).Error; err != nil {
		t.Fatal(err)
	}
	if migrated.Name != defaultMeterDisplayBusinessConfigName || migrated.Description != defaultMeterDisplayBusinessConfigDescription || migrated.Enabled != legacy.Enabled || migrated.Sort != legacy.Sort {
		t.Fatalf("migration did not upgrade metadata correctly: %#v", migrated)
	}
	var value map[string]interface{}
	if err := json.Unmarshal([]byte(migrated.Value), &value); err != nil {
		t.Fatal(err)
	}
	if value["show_unit"] != false || value["water_decimals"] != float64(1) || value["electric_decimals"] != float64(1) || value["gas_decimals"] != float64(1) || value["amount_decimals"] != float64(2) {
		t.Fatalf("unexpected migrated value: %#v", value)
	}
	if _, exists := value["reading_decimals"]; exists {
		t.Fatalf("legacy reading_decimals remained: %#v", value)
	}
	var options businessConfigJSONOptions
	if err := json.Unmarshal([]byte(migrated.Options), &options); err != nil {
		t.Fatal(err)
	}
	if len(options.Fields) != 5 || options.Fields[1].Key != "water_decimals" || options.Fields[2].Key != "electric_decimals" || options.Fields[3].Key != "gas_decimals" || options.Fields[4].Readonly || len(options.Fields[4].Options) != 3 {
		t.Fatalf("unexpected migrated options: %#v", options)
	}

	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	var repeated BusinessConfig
	if err := env.db.First(&repeated, migrated.ID).Error; err != nil {
		t.Fatal(err)
	}
	if repeated.Value != migrated.Value || repeated.Options != migrated.Options {
		t.Fatalf("repeat migration changed new schema: before=%#v after=%#v", migrated, repeated)
	}
}

func TestBusinessConfigSeedUpgradesAmountDecimalsSchema(t *testing.T) {
	env := setupEnv(t)
	var oldOptions businessConfigJSONOptions
	if err := json.Unmarshal([]byte(defaultMeterDisplayBusinessConfigOptions), &oldOptions); err != nil {
		t.Fatal(err)
	}
	oldOptions.Fields[4].Options = []businessConfigOption{{Label: "2", Value: "2"}}
	oldOptions.Fields[4].Readonly = true
	rawOldOptions, err := json.Marshal(oldOptions)
	if err != nil {
		t.Fatal(err)
	}
	current := BusinessConfig{
		Name:        "旧配置名",
		Key:         meterDisplayBusinessConfigKey,
		Type:        businessConfigTypeJSON,
		Value:       `{"show_unit":false,"water_decimals":0,"electric_decimals":1,"gas_decimals":2,"amount_decimals":2}`,
		Options:     string(rawOldOptions),
		Description: "旧说明",
		Enabled:     false,
		Sort:        4,
	}
	if err := env.db.Create(&current).Error; err != nil {
		t.Fatal(err)
	}
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatalf("upgrade amount schema: %v", err)
	}
	var upgraded BusinessConfig
	if err := env.db.First(&upgraded, current.ID).Error; err != nil {
		t.Fatal(err)
	}
	if upgraded.Name != defaultMeterDisplayBusinessConfigName || upgraded.Description != defaultMeterDisplayBusinessConfigDescription || upgraded.Enabled != current.Enabled || upgraded.Sort != current.Sort {
		t.Fatalf("unexpected upgraded metadata: %#v", upgraded)
	}
	var beforeValue, afterValue interface{}
	if err := decodeBusinessConfigJSON([]byte(current.Value), &beforeValue); err != nil {
		t.Fatal(err)
	}
	if err := decodeBusinessConfigJSON([]byte(upgraded.Value), &afterValue); err != nil {
		t.Fatal(err)
	}
	if !businessConfigJSONValuesEqual(beforeValue, afterValue) {
		t.Fatalf("upgrade changed user values: before=%s after=%s", current.Value, upgraded.Value)
	}
	var options businessConfigJSONOptions
	if err := json.Unmarshal([]byte(upgraded.Options), &options); err != nil {
		t.Fatal(err)
	}
	if options.Fields[4].Readonly || len(options.Fields[4].Options) != 3 {
		t.Fatalf("amount_decimals is still readonly: %#v", options.Fields[4])
	}
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatalf("repeat amount schema upgrade: %v", err)
	}
	var repeated BusinessConfig
	if err := env.db.First(&repeated, current.ID).Error; err != nil {
		t.Fatal(err)
	}
	if repeated.Value != upgraded.Value || repeated.Options != upgraded.Options || repeated.Name != upgraded.Name || repeated.Description != upgraded.Description {
		t.Fatalf("repeat upgrade changed config: before=%#v after=%#v", upgraded, repeated)
	}
}

func TestMeterDisplayFormatterUsesBusinessConfig(t *testing.T) {
	env := setupEnv(t)
	formatter := loadMeterDisplayFormatter(env.db)
	if formatter.amount(12.3) != "12.30" || formatter.reading("water", 12.3) != "12.30" || formatter.reading("electric", 12.3) != "12.30" || formatter.reading("gas", 12.3) != "12.30" {
		t.Fatalf("unexpected default formatter: %#v", formatter)
	}
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatal(err)
	}
	var configured BusinessConfig
	if err := env.db.Where("`key` = ?", meterDisplayBusinessConfigKey).First(&configured).Error; err != nil {
		t.Fatal(err)
	}
	w := env.do(http.MethodPut, "/api/admin/rental/business-configs/"+itoa(configured.ID), map[string]interface{}{"value": map[string]interface{}{
		"show_unit": false, "water_decimals": 0, "electric_decimals": 1, "gas_decimals": 2, "amount_decimals": 1,
	}})
	if w.Code != http.StatusOK {
		t.Fatalf("update amount decimals = %d %s", w.Code, w.Body.String())
	}
	formatter = loadMeterDisplayFormatter(env.db)
	if formatter.amount(1234.56) != "1234.6" || formatter.reading("water", 12.3) != "12" || formatter.reading("electric", 45.6) != "45.6" || formatter.reading("gas", 78.9) != "78.90" {
		t.Fatalf("unexpected configured formatter: %#v", formatter)
	}
	if formatConfiguredAmount(env.db, 1234.56) != "1234.6" || formatConfiguredReading(env.db, "gas", 78.9) != "78.90" {
		t.Fatal("convenience formatter helpers ignored business config")
	}
}

func TestBillAndRoomExportUseConfiguredDecimals(t *testing.T) {
	env := setupEnv(t)
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatal(err)
	}
	if err := env.db.Model(&BusinessConfig{}).Where("`key` = ?", meterDisplayBusinessConfigKey).
		Update("value", `{"show_unit":true,"water_decimals":0,"electric_decimals":1,"gas_decimals":2,"amount_decimals":1}`).Error; err != nil {
		t.Fatal(err)
	}
	w := env.do(http.MethodPost, "/api/rental/rooms", map[string]interface{}{
		"room_no": "FMT-1", "default_rent": 1234.56, "default_sanitation_fee": 10.2, "default_management_fee": 5,
		"initial_water": 12.3, "initial_elec": 45.6, "initial_gas": 78.9, "elec_price": 1.2, "gas_price": 3.5,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create room: %d %s", w.Code, w.Body.String())
	}
	roomID := uint(field(t, decodeBody(t, w), "data", "id").(float64))
	bill := Bill{
		UserID: env.adminID, LedgerID: env.personalLedger, RoomID: roomID, RoomNo: "FMT-1", TenantName: "格式租户", Period: "2026-11",
		Rent: 1234.56, WaterLast: 12.3, WaterNow: 13.4, ElecLast: 45.6, ElecNow: 46.7, GasLast: 78.9, GasNow: 89.01,
		WaterPrice: 5, ElecPrice: 1.2, GasPrice: 3.5, SanitationFee: 10.2, ManagementFee: 5, PaidAmount: 100,
	}
	if err := env.db.Create(&bill).Error; err != nil {
		t.Fatal(err)
	}

	w = env.do(http.MethodGet, "/api/rental/export", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("bill export: %d %s", w.Code, w.Body.String())
	}
	billRows := parseBusinessConfigTestCSV(t, w.Body.String())
	if len(billRows) != 2 {
		t.Fatalf("bill export rows = %d, want 2", len(billRows))
	}
	billRow := billRows[1]
	for index, want := range map[int]string{
		3: "1234.56", 4: "12.3", 5: "13.4", 6: "45.6", 7: "46.7", 8: "78.90", 9: "89.01",
		10: "5.0", 11: "1.2", 12: "3.5", 13: "10.2", 14: "5.0", 15: "100.0",
	} {
		if billRow[index] != want {
			t.Errorf("bill export column %d = %q, want %q", index, billRow[index], want)
		}
	}

	w = env.do(http.MethodGet, "/api/rental/rooms/export", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("room export: %d %s", w.Code, w.Body.String())
	}
	roomRows := parseBusinessConfigTestCSV(t, w.Body.String())
	if len(roomRows) != 2 {
		t.Fatalf("room export rows = %d, want 2", len(roomRows))
	}
	roomRow := roomRows[1]
	for index, want := range map[int]string{
		5: "1234.56", 6: "10.2", 7: "5.0", 11: "1.2", 12: "3.5", 13: "12.3", 14: "45.6", 15: "78.90",
	} {
		if roomRow[index] != want {
			t.Errorf("room export column %d = %q, want %q", index, roomRow[index], want)
		}
	}
}

func TestBusinessConfigValueUpdateAndAudit(t *testing.T) {
	env := setupEnv(t)
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatal(err)
	}
	_, normalToken := registerBusinessConfigTestUser(t, env, "business-normal")

	if w := doJSON(env.r, http.MethodGet, "/api/rental/business-configs", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous public read = %d, want 401", w.Code)
	}
	public := businessConfigDataArray(t, env.do(http.MethodGet, "/api/rental/business-configs", nil))
	meterPublic := findBusinessConfigView(t, public, meterDisplayBusinessConfigKey)
	if meterPublic == nil {
		t.Fatalf("public configs missing meter_display: %#v", public)
	}
	if _, ok := meterPublic["value"].(map[string]interface{}); !ok {
		t.Fatalf("public json value not parsed: %#v", meterPublic)
	}

	admin := businessConfigDataArray(t, env.do(http.MethodGet, "/api/admin/rental/business-configs", nil))
	seedView := findBusinessConfigView(t, admin, meterDisplayBusinessConfigKey)
	if seedView == nil {
		t.Fatalf("admin configs missing meter_display: %#v", admin)
	}
	if seedView["value_raw"] == nil || seedView["options_raw"] == nil || seedView["options"].(map[string]interface{})["mode"] != "fixed" {
		t.Fatalf("admin seed view missing parsed/raw fields: %#v", seedView)
	}

	text := BusinessConfig{
		Name: "文本配置", Key: "custom_text", Type: businessConfigTypeText, Value: "hello",
		Description: "初始描述", Enabled: false, Sort: 5,
	}
	if err := env.db.Create(&text).Error; err != nil {
		t.Fatal(err)
	}
	fixtures := []BusinessConfig{
		{Name: "开关配置", Key: "custom_switch", Type: businessConfigTypeSwitch, Value: "true", Enabled: true},
		{Name: "单选配置", Key: "custom_radio", Type: businessConfigTypeRadio, Value: "a", Options: `{"options":[{"label":"甲","value":"a"},{"label":"乙","value":"b"}]}`, Enabled: true},
		{Name: "多选配置", Key: "custom_multi", Type: businessConfigTypeMultiselect, Value: `["a","b"]`, Options: `{"options":[{"label":"甲","value":"a"},{"label":"乙","value":"b"}]}`, Enabled: true},
		{Name: "对象配置", Key: "custom_json", Type: businessConfigTypeJSON, Value: `{"free":true}`, Options: `{"mode":"dynamic","fields":[]}`, Enabled: true},
	}
	for i := range fixtures {
		if err := env.db.Create(&fixtures[i]).Error; err != nil {
			t.Fatal(err)
		}
	}

	if w := env.do(http.MethodPost, "/api/admin/rental/business-configs", map[string]interface{}{
		"name": "新增", "key": "new_config", "type": "text", "value": "x",
	}); w.Code != http.StatusNotFound {
		t.Fatalf("create endpoint = %d, want 404", w.Code)
	}
	if w := env.do(http.MethodDelete, "/api/admin/rental/business-configs/"+itoa(text.ID), nil); w.Code != http.StatusNotFound {
		t.Fatalf("delete endpoint = %d, want 404", w.Code)
	}

	admin = businessConfigDataArray(t, env.do(http.MethodGet, "/api/admin/rental/business-configs", nil))
	// 内置种子 + 1 条禁用文本 + 4 条 fixture；新建接口返回 404，不会入库。
	// 2026-12-13 新增两条租客导入配置，2026-12-26 新增图片上传压缩配置（image_upload）。
	if len(admin) != 13 {
		t.Fatalf("admin configs after fixtures = %d, want 13", len(admin))
	}
	textView := findBusinessConfigView(t, admin, "custom_text")
	if textView["value"] != "hello" || textView["value_raw"] != "hello" || textView["enabled"] != false {
		t.Fatalf("unexpected text view: %#v", textView)
	}
	radioView := findBusinessConfigView(t, admin, "custom_radio")
	if radioView["value"] != "a" || radioView["options"].(map[string]interface{})["options"] == nil || radioView["options_raw"] == nil {
		t.Fatalf("radio parsed fields missing: %#v", radioView)
	}
	multiView := findBusinessConfigView(t, admin, "custom_multi")
	if _, ok := multiView["value"].([]interface{}); !ok || len(multiView["value"].([]interface{})) != 2 {
		t.Fatalf("multiselect value not parsed as array: %#v", multiView)
	}
	jsonView := findBusinessConfigView(t, admin, "custom_json")
	if jsonView["value"].(map[string]interface{})["free"] != true || jsonView["options"].(map[string]interface{})["mode"] != "dynamic" {
		t.Fatalf("json parsed fields missing: %#v", jsonView)
	}

	public = businessConfigDataArray(t, doJSON(env.r, http.MethodGet, "/api/rental/business-configs", normalToken, nil))
	if findBusinessConfigView(t, public, "custom_text") != nil {
		t.Fatal("disabled config leaked through public endpoint")
	}
	if findBusinessConfigView(t, public, "custom_switch")["value"] != true {
		t.Fatal("switch value was not parsed as bool")
	}

	updatePath := "/api/admin/rental/business-configs/" + itoa(text.ID)
	if w := env.do(http.MethodPut, updatePath, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("empty update body = %d, want 400", w.Code)
	}
	for _, body := range []map[string]interface{}{
		{},
		{"name": "文本配置"},
		{"value": "changed", "name": "文本配置"},
		{"value": "changed", "key": "custom_text"},
		{"value": "changed", "type": "text"},
		{"value": "changed", "options": ""},
		{"value": "changed", "description": "初始描述"},
		{"value": "changed", "enabled": false},
		{"value": "changed", "sort": 5},
		{"value": "changed", "unknown": true},
	} {
		if w := env.do(http.MethodPut, updatePath, body); w.Code != http.StatusBadRequest {
			t.Fatalf("non-value update %#v = %d, want 400", body, w.Code)
		}
	}
	var unchanged BusinessConfig
	if err := env.db.First(&unchanged, text.ID).Error; err != nil {
		t.Fatal(err)
	}
	if unchanged.Value != "hello" || unchanged.Name != "文本配置" || unchanged.Key != "custom_text" || unchanged.Type != businessConfigTypeText || unchanged.Options != "" || unchanged.Description != "初始描述" || unchanged.Enabled || unchanged.Sort != 5 {
		t.Fatalf("rejected update changed config: %#v", unchanged)
	}

	w := env.do(http.MethodPut, updatePath, map[string]interface{}{"value": "changed"})
	if w.Code != http.StatusOK {
		t.Fatalf("value update = %d %s", w.Code, w.Body.String())
	}
	updated := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if updated["name"] != "文本配置" || updated["value"] != "changed" || updated["enabled"] != false || updated["sort"] != float64(5) {
		t.Fatalf("unexpected updated view: %#v", updated)
	}

	var auditCount int64
	if err := env.db.Model(&database.AuditLog{}).
		Where("target_type = ? AND action = ?", "business_config", businessConfigUpdateAuditAction).
		Count(&auditCount).Error; err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("business config update audit rows = %d, want 1", auditCount)
	}
}

func TestBusinessConfigPermissions(t *testing.T) {
	env := setupEnv(t)
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatal(err)
	}
	normalID, normalToken := registerBusinessConfigTestUser(t, env, "business-perm-user")
	tenantID, tenantToken := registerBusinessConfigTestUser(t, env, "business-perm-tenant")
	limitedID, limitedToken := registerBusinessConfigTestUser(t, env, "business-perm-limited")
	configsID, configsToken := registerBusinessConfigTestUser(t, env, "business-perm-configs")
	setBusinessConfigTestRole(t, env, tenantID, user.RoleTenant, nil)
	setBusinessConfigTestRole(t, env, limitedID, user.RoleAdmin, []string{user.AdminPermUsers})
	setBusinessConfigTestRole(t, env, configsID, user.RoleAdmin, []string{user.AdminPermConfigs})

	if w := doJSON(env.r, http.MethodGet, "/api/rental/business-configs", normalToken, nil); w.Code != http.StatusOK {
		t.Fatalf("normal user public read = %d, want 200", w.Code)
	}
	if w := doJSON(env.r, http.MethodGet, "/api/rental/business-configs", tenantToken, nil); w.Code != http.StatusForbidden {
		t.Fatalf("tenant public read = %d, want 403", w.Code)
	}
	for _, actor := range []struct {
		name  string
		token string
	}{{name: "normal user", token: normalToken}, {name: "admin without configs", token: limitedToken}} {
		for _, tc := range []struct {
			method string
			path   string
			body   interface{}
			want   int
		}{
			{method: http.MethodGet, path: "/api/admin/rental/business-configs", want: http.StatusForbidden},
			{method: http.MethodPost, path: "/api/admin/rental/business-configs", body: map[string]interface{}{"name": "越权", "key": "forbidden", "type": "text", "value": "x"}, want: http.StatusNotFound},
			{method: http.MethodPut, path: "/api/admin/rental/business-configs/1", body: map[string]interface{}{"value": "x"}, want: http.StatusForbidden},
			{method: http.MethodDelete, path: "/api/admin/rental/business-configs/1", want: http.StatusNotFound},
		} {
			if w := doJSON(env.r, tc.method, tc.path, actor.token, tc.body); w.Code != tc.want {
				t.Fatalf("%s %s %s = %d, want %d", actor.name, tc.method, tc.path, w.Code, tc.want)
			}
		}
	}
	if w := doJSON(env.r, http.MethodGet, "/api/admin/rental/business-configs", configsToken, nil); w.Code != http.StatusOK {
		t.Fatalf("configs admin read = %d, want 200", w.Code)
	}
	if w := doJSON(env.r, http.MethodPost, "/api/admin/rental/business-configs", configsToken, map[string]interface{}{
		"name": "配置管理员创建", "key": "configs_admin_created", "type": "text", "value": "ok",
	}); w.Code != http.StatusNotFound {
		t.Fatalf("configs admin create = %d, want 404", w.Code)
	}
	var seeded BusinessConfig
	if err := env.db.Where("`key` = ?", meterDisplayBusinessConfigKey).First(&seeded).Error; err != nil {
		t.Fatal(err)
	}
	if w := doJSON(env.r, http.MethodPut, "/api/admin/rental/business-configs/"+itoa(seeded.ID), configsToken, map[string]interface{}{"value": map[string]interface{}{
		"show_unit": false, "water_decimals": 1, "electric_decimals": 1, "gas_decimals": 1, "amount_decimals": 2,
	}}); w.Code != http.StatusOK {
		t.Fatalf("configs admin update = %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(env.r, http.MethodDelete, "/api/admin/rental/business-configs/"+itoa(seeded.ID), configsToken, nil); w.Code != http.StatusNotFound {
		t.Fatalf("configs admin delete = %d, want 404", w.Code)
	}

	var normal database.User
	if err := env.db.First(&normal, normalID).Error; err != nil {
		t.Fatal(err)
	}
	if normal.Role != user.RoleUser {
		t.Fatalf("normal user role changed: %q", normal.Role)
	}
}

func registerBusinessConfigTestUser(t *testing.T, env *testEnv, username string) (uint, string) {
	t.Helper()
	w := doJSON(env.r, http.MethodPost, "/api/auth/register", "", map[string]interface{}{
		"username": username, "password": "secret123",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("register %s: %d %s", username, w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	id := uint(field(t, body, "data", "user", "id").(float64))
	token := field(t, body, "data", "token").(string)
	return id, token
}

func setBusinessConfigTestRole(t *testing.T, env *testEnv, id uint, role string, perms []string) {
	t.Helper()
	var actor database.User
	if err := env.db.First(&actor, id).Error; err != nil {
		t.Fatal(err)
	}
	actor.Role = role
	actor.IsSuper = false
	actor.AdminPerms = perms
	if err := env.db.Save(&actor).Error; err != nil {
		t.Fatal(err)
	}
}

func businessConfigDataArray(t *testing.T, w *httptest.ResponseRecorder) []interface{} {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("business config response = %d %s", w.Code, w.Body.String())
	}
	data, ok := field(t, decodeBody(t, w), "data").([]interface{})
	if !ok {
		t.Fatal("business config data is not an array")
	}
	return data
}

func findBusinessConfigView(t *testing.T, rows []interface{}, key string) map[string]interface{} {
	t.Helper()
	for _, row := range rows {
		view, ok := row.(map[string]interface{})
		if ok && view["key"] == key {
			return view
		}
	}
	return nil
}

func parseBusinessConfigTestCSV(t *testing.T, body string) [][]string {
	t.Helper()
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\ufeff")))
	records, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	return records
}

func TestImageUploadBusinessConfigSeedAndValidation(t *testing.T) {
	env := setupEnv(t)
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatalf("seed: %v", err)
	}
	var seeded BusinessConfig
	if err := env.db.Where("`key` = ?", imageUploadBusinessConfigKey).First(&seeded).Error; err != nil {
		t.Fatalf("query seeded image upload config: %v", err)
	}
	if seeded.Name != defaultImageUploadConfigName || seeded.Type != businessConfigTypeJSON || !seeded.Enabled || seeded.Sort != 25 {
		t.Fatalf("unexpected image upload config metadata: %#v", seeded)
	}
	var value struct {
		Enabled bool   `json:"enabled"`
		Level   string `json:"level"`
	}
	if err := json.Unmarshal([]byte(seeded.Value), &value); err != nil {
		t.Fatalf("decode value: %v", err)
	}
	if !value.Enabled || value.Level != "standard" {
		t.Fatalf("unexpected default value: %#v", value)
	}
	var options businessConfigJSONOptions
	if err := json.Unmarshal([]byte(seeded.Options), &options); err != nil {
		t.Fatalf("decode options: %v", err)
	}
	if options.Mode != businessConfigJSONModeFixed || len(options.Fields) != 2 || options.Fields[0].Type != businessConfigTypeSwitch || options.Fields[1].Type != businessConfigTypeRadio || len(options.Fields[1].Options) != 3 {
		t.Fatalf("unexpected image upload options: %#v", options)
	}
	if _, _, err := normalizeBusinessConfigInput(imageUploadBusinessConfigKey, seeded.Type, []byte(seeded.Options), []byte(`{"enabled":true,"level":"low"}`)); err == nil || !strings.Contains(err.Error(), "不在 options") {
		t.Fatalf("invalid level error = %v, want 不在 options", err)
	}
	if raw, _, err := normalizeBusinessConfigInput(imageUploadBusinessConfigKey, seeded.Type, []byte(seeded.Options), []byte(`{"enabled":false,"level":"high"}`)); err != nil || raw != `{"enabled":false,"level":"high"}` {
		t.Fatalf("normalize valid config = %q, err = %v", raw, err)
	}
	if err := seedBusinessConfigs(env.db); err != nil {
		t.Fatalf("repeat seed: %v", err)
	}
	var count int64
	if err := env.db.Model(&BusinessConfig{}).Where("`key` = ?", imageUploadBusinessConfigKey).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("image upload config count = %d, err = %v", count, err)
	}
}
