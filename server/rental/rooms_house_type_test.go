package rental

import (
	"encoding/csv"
	"net/http"
	"strings"
	"testing"

	"gorm.io/gorm"
)

func TestRoomHouseTypeCRUDAndFilterCompatibility(t *testing.T) {
	env := setupEnv(t)
	create := func(body map[string]interface{}) map[string]interface{} {
		t.Helper()
		w := env.do(http.MethodPost, "/api/rental/rooms", body)
		if w.Code != http.StatusOK {
			t.Fatalf("create room: %d %s", w.Code, w.Body.String())
		}
		view := field(t, decodeBody(t, w), "data").(map[string]interface{})
		if _, exposed := view["house_style"]; exposed {
			t.Fatalf("legacy house_style leaked in API response: %#v", view)
		}
		return view
	}

	rural := create(map[string]interface{}{
		"room_no": "R-1", "house_type": "rural", "building": "1栋", "unit": "1单元", "floor": "3",
	})
	if rural["house_type"] != "rural" || rural["building"] != "1栋" || rural["unit"] != "1单元" || rural["floor"] != "3" {
		t.Fatalf("rural room lost location fields: %#v", rural)
	}
	legacy := create(map[string]interface{}{
		"room_no": "L-1", "house_style": "rural", "building": "2栋", "unit": "2单元", "floor": "4",
	})
	if legacy["house_type"] != "rural" || legacy["building"] != "2栋" || legacy["unit"] != "2单元" || legacy["floor"] != "4" {
		t.Fatalf("legacy house_style input not normalized: %#v", legacy)
	}
	preferred := create(map[string]interface{}{
		"room_no": "P-1", "house_type": "estate", "house_style": "rural", "building": "3栋",
	})
	if preferred["house_type"] != "estate" || preferred["building"] != "3栋" {
		t.Fatalf("house_type did not take precedence: %#v", preferred)
	}
	defaulted := create(map[string]interface{}{"room_no": "D-1"})
	if defaulted["house_type"] != "estate" {
		t.Fatalf("default house type = %#v, want estate", defaulted["house_type"])
	}
	if w := env.do(http.MethodPost, "/api/rental/rooms", map[string]interface{}{
		"room_no": "BAD-TYPE", "house_type": "villa",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid house type = %d, want 400", w.Code)
	}

	preferredID := uint(preferred["id"].(float64))
	if w := env.do(http.MethodPut, "/api/rental/rooms/"+itoa(preferredID), map[string]interface{}{
		"room_no": "P-1", "house_style": "rural", "building": "4栋", "unit": "4单元", "floor": "8",
	}); w.Code != http.StatusOK {
		t.Fatalf("legacy update: %d %s", w.Code, w.Body.String())
	} else if updated := field(t, decodeBody(t, w), "data").(map[string]interface{}); updated["house_type"] != "rural" || updated["building"] != "4栋" || updated["unit"] != "4单元" || updated["floor"] != "8" {
		t.Fatalf("legacy update not normalized: %#v", updated)
	}
	ruralID := uint(rural["id"].(float64))
	if w := env.do(http.MethodPut, "/api/rental/rooms/"+itoa(ruralID), map[string]interface{}{
		"room_no": "R-1", "house_type": "estate", "building": "5栋", "unit": "5单元", "floor": "10",
	}); w.Code != http.StatusOK {
		t.Fatalf("house_type update: %d %s", w.Code, w.Body.String())
	} else if updated := field(t, decodeBody(t, w), "data").(map[string]interface{}); updated["house_type"] != "estate" || updated["building"] != "5栋" {
		t.Fatalf("house_type update lost location: %#v", updated)
	}

	for _, tc := range []struct {
		query string
		want  map[string]bool
	}{
		{query: "house_type=rural", want: map[string]bool{"L-1": true, "P-1": true}},
		{query: "house_style=rural", want: map[string]bool{"L-1": true, "P-1": true}},
		{query: "house_type=estate&house_style=rural", want: map[string]bool{"R-1": true, "D-1": true}},
	} {
		w := env.do(http.MethodGet, "/api/rental/rooms?"+tc.query, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("list %s: %d %s", tc.query, w.Code, w.Body.String())
		}
		items := env.items(decodeBody(t, w))
		got := map[string]bool{}
		for _, item := range items {
			got[item.(map[string]interface{})["room_no"].(string)] = true
		}
		if len(got) != len(tc.want) {
			t.Fatalf("list %s = %#v, want %#v", tc.query, got, tc.want)
		}
		for roomNo := range tc.want {
			if !got[roomNo] {
				t.Fatalf("list %s = %#v, missing %s", tc.query, got, roomNo)
			}
		}
	}
}

func TestRoomUpdateWithoutHouseTypePreservesExisting(t *testing.T) {
	env := setupEnv(t)
	for _, tc := range []struct {
		roomNo    string
		houseType string
	}{
		{roomNo: "KEEP-RURAL", houseType: roomHouseTypeRural},
		{roomNo: "KEEP-ESTATE", houseType: roomHouseTypeEstate},
	} {
		w := env.do(http.MethodPost, "/api/rental/rooms", map[string]interface{}{
			"room_no": tc.roomNo, "house_type": tc.houseType, "default_rent": 800,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("create %s: %d %s", tc.roomNo, w.Code, w.Body.String())
		}
		id := uint(field(t, decodeBody(t, w), "data", "id").(float64))
		w = env.do(http.MethodPut, "/api/rental/rooms/"+itoa(id), map[string]interface{}{
			"room_no": tc.roomNo, "default_rent": 900, "notes": "旧客户端更新",
		})
		if w.Code != http.StatusOK {
			t.Fatalf("legacy update %s: %d %s", tc.roomNo, w.Code, w.Body.String())
		}
		updated := field(t, decodeBody(t, w), "data").(map[string]interface{})
		if updated["house_type"] != tc.houseType || updated["default_rent"] != float64(900) {
			t.Fatalf("legacy update %s = %#v, want house_type=%s", tc.roomNo, updated, tc.houseType)
		}
	}

	legacy := Room{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "LEGACY-DB", HouseStyle: roomHouseTypeRural}
	if err := env.db.Session(&gorm.Session{SkipHooks: true}).Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	w := env.do(http.MethodPut, "/api/rental/rooms/"+itoa(legacy.ID), map[string]interface{}{
		"room_no": "LEGACY-DB", "default_rent": 1000,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("legacy db update: %d %s", w.Code, w.Body.String())
	}
	if updated := field(t, decodeBody(t, w), "data").(map[string]interface{}); updated["house_type"] != roomHouseTypeRural {
		t.Fatalf("legacy db house_type = %#v, want rural", updated["house_type"])
	}
}

func TestMigrateRoomHouseTypes(t *testing.T) {
	env := setupEnv(t)
	rows := []Room{
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "OLD-STYLE-RURAL", HouseStyle: roomHouseTypeRural, Building: "1栋"},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "OLD-STYLE-ESTATE", HouseStyle: roomHouseTypeEstate},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "KEEP-TYPE", HouseType: roomHouseTypeRural, HouseStyle: roomHouseTypeEstate},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "INFER-RURAL"},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "INFER-ESTATE", Building: "2栋"},
		{UserID: env.adminID, LedgerID: env.personalLedger, RoomNo: "KEEP-TYPE-ESTATE", HouseType: roomHouseTypeEstate, HouseStyle: roomHouseTypeRural},
	}
	for i := range rows {
		if err := env.db.Session(&gorm.Session{SkipHooks: true}).Create(&rows[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := migrateRoomHouseTypes(env.db); err != nil {
		t.Fatalf("migrate room house types: %v", err)
	}
	want := map[string]string{
		"OLD-STYLE-RURAL": roomHouseTypeRural, "OLD-STYLE-ESTATE": roomHouseTypeEstate,
		"KEEP-TYPE": roomHouseTypeRural, "INFER-RURAL": roomHouseTypeRural,
		"INFER-ESTATE": roomHouseTypeEstate, "KEEP-TYPE-ESTATE": roomHouseTypeEstate,
	}
	for roomNo, houseType := range want {
		var room Room
		if err := env.db.Where("room_no = ?", roomNo).First(&room).Error; err != nil {
			t.Fatal(err)
		}
		if room.HouseType != houseType {
			t.Fatalf("room %s house_type = %q, want %q", roomNo, room.HouseType, houseType)
		}
	}
	var legacy Room
	if err := env.db.Where("room_no = ?", "OLD-STYLE-RURAL").First(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	if legacy.HouseStyle != roomHouseTypeRural || !env.db.Migrator().HasColumn(&Room{}, "house_style") {
		t.Fatalf("legacy house_style column/value was not preserved: %#v", legacy)
	}
	if err := migrateRoomHouseTypes(env.db); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	for roomNo, houseType := range want {
		var room Room
		if err := env.db.Where("room_no = ?", roomNo).First(&room).Error; err != nil {
			t.Fatal(err)
		}
		if room.HouseType != houseType {
			t.Fatalf("repeat migration changed %s to %q, want %q", roomNo, room.HouseType, houseType)
		}
	}
}

func TestRoomHouseTypeImportExportAndTemplates(t *testing.T) {
	env := setupEnv(t)
	w := env.do(http.MethodGet, "/api/rental/rooms/template", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "房源类型") || strings.Contains(w.Body.String(), "房源形态") {
		t.Fatalf("room template missing new house type column: %d %s", w.Code, w.Body.String())
	}

	newHeader := strings.Join(roomColumns[:], ",")
	ruralRow := strings.Join([]string{
		"R-NEW", "乡村", "1栋", "1单元", "2", "1000", "0", "0", "1", "2", "0", "0", "0", "新模板", "", "", "rural",
	}, ",")
	w = importRoomsCSVBody(env, newHeader+"\n"+ruralRow+"\n")
	if w.Code != http.StatusOK {
		t.Fatalf("import new template: %d %s", w.Code, w.Body.String())
	}
	if room := findImportedRoom(t, env, "乡村", "R-NEW"); room.HouseType != roomHouseTypeRural || room.Building != "1栋" || room.Unit != "1单元" || room.Floor != "2" {
		t.Fatalf("imported new house type room = %#v", room)
	}

	legacyHeader := strings.Replace(newHeader, "房源类型", "房源形态", 1)
	legacyRow := strings.Join([]string{
		"R-OLD", "乡村", "2栋", "2单元", "3", "1100", "0", "0", "1", "2", "0", "0", "0", "旧表头", "", "", "rural",
	}, ",")
	w = importRoomsCSVBody(env, legacyHeader+"\n"+legacyRow+"\n")
	if w.Code != http.StatusOK {
		t.Fatalf("import legacy house style header: %d %s", w.Code, w.Body.String())
	}
	if room := findImportedRoom(t, env, "乡村", "R-OLD"); room.HouseType != roomHouseTypeRural || room.Building != "2栋" || room.Unit != "2单元" || room.Floor != "3" {
		t.Fatalf("imported legacy header room = %#v", room)
	}

	w = env.do(http.MethodGet, "/api/rental/rooms/export", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("export rooms: %d %s", w.Code, w.Body.String())
	}
	records := parseRoomHouseTypeCSV(t, w.Body.String())
	hasHouseType := false
	for _, h := range records[0] {
		if h == "房源类型" {
			hasHouseType = true
		}
	}
	if len(records) < 2 || !hasHouseType {
		t.Fatalf("export header missing new house type column: %#v", records)
	}
	legacyExport := strings.Replace(w.Body.String(), "房源类型", "房源形态", 1)
	w = importRoomsCSVBody(env, strings.TrimPrefix(legacyExport, "\ufeff"))
	if w.Code != http.StatusOK {
		t.Fatalf("reimport legacy export header: %d %s", w.Code, w.Body.String())
	}
	res := field(t, decodeBody(t, w), "data").(map[string]interface{})
	if res["created"].(float64) != 0 || res["updated"].(float64) != 2 {
		t.Fatalf("legacy export reimport = %#v, want updated=2", res)
	}
}

func parseRoomHouseTypeCSV(t *testing.T, body string) [][]string {
	t.Helper()
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\ufeff")))
	records, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("parse room CSV: %v", err)
	}
	return records
}
