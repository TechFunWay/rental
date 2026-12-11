package rental

import (
	"encoding/csv"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestRoomDimensionFiltersAcrossListsAndExports(t *testing.T) {
	env := setupEnv(t)
	otherID, otherToken := registerRoomDimensionUser(t, env, "dimension-other")
	otherLedger := personalLedgerOf(env.db, otherID)
	if otherLedger == nil {
		t.Fatal("other user personal ledger missing")
	}
	seedRoomDimensionFixtures(t, env, env.adminID, env.personalLedger, "A")
	seedRoomDimensionFixtures(t, env, otherID, otherLedger.ID, "B")

	endpoints := []struct {
		name          string
		listPath      string
		exportPath    string
		exportRoomCol int
	}{
		{name: "rooms", listPath: "/api/rental/rooms", exportRoomCol: -1},
		{name: "bills", listPath: "/api/rental/bills", exportPath: "/api/rental/export", exportRoomCol: 0},
		{name: "payments", listPath: "/api/rental/payments", exportPath: "/api/rental/payments/export", exportRoomCol: 1},
		{name: "meters", listPath: "/api/rental/meter-records", exportPath: "/api/rental/meter-records/export", exportRoomCol: 2},
		{name: "tenants", listPath: "/api/rental/tenants", exportPath: "/api/rental/tenants/export", exportRoomCol: 1},
	}
	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{name: "empty values do not filter", query: "community=&building=&unit=&floor=", want: []string{"A1", "A2", "A3"}},
		{name: "community", query: "community=C1", want: []string{"A1", "A2", "A3"}},
		{name: "building", query: "building=B1", want: []string{"A1", "A2"}},
		{name: "unit", query: "unit=U1", want: []string{"A1", "A3"}},
		{name: "floor", query: "floor=F1", want: []string{"A1", "A3"}},
		{name: "combined intersection", query: "community=C1&building=B1&unit=U1&floor=F1", want: []string{"A1"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, endpoint := range endpoints {
				t.Run(endpoint.name, func(t *testing.T) {
					listPath := endpoint.listPath
					if tc.query != "" {
						listPath += "?" + tc.query
					}
					w := doJSON(env.r, http.MethodGet, listPath, env.token, nil)
					if w.Code != http.StatusOK {
						t.Fatalf("list %s: %d %s", listPath, w.Code, w.Body.String())
					}
					items := field(t, decodeBody(t, w), "data", "items").([]interface{})
					got := roomDimensionListSet(items)
					assertRoomDimensionSet(t, got, tc.want, "list "+endpoint.name)
					if endpoint.exportPath == "" {
						return
					}
					exportPath := endpoint.exportPath
					if tc.query != "" {
						exportPath += "?" + tc.query
					}
					w = doJSON(env.r, http.MethodGet, exportPath, env.token, nil)
					if w.Code != http.StatusOK {
						t.Fatalf("export %s: %d %s", exportPath, w.Code, w.Body.String())
					}
					records := parseRoomDimensionCSV(t, w.Body.String())
					if len(records) == 0 {
						t.Fatal("export missing header")
					}
					got = map[string]bool{}
					for _, row := range records[1:] {
						if endpoint.exportRoomCol >= 0 && endpoint.exportRoomCol < len(row) {
							got[row[endpoint.exportRoomCol]] = true
						}
					}
					assertRoomDimensionSet(t, got, tc.want, "export "+endpoint.name)
				})
			}
		})
	}

	for _, endpoint := range endpoints {
		t.Run("ledger isolation "+endpoint.name, func(t *testing.T) {
			query := "?community=C1&building=B1&unit=U1&floor=F1"
			w := doJSON(env.r, http.MethodGet, endpoint.listPath+query, otherToken, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("other list: %d %s", w.Code, w.Body.String())
			}
			items := field(t, decodeBody(t, w), "data", "items").([]interface{})
			assertRoomDimensionSet(t, roomDimensionListSet(items), []string{"B1"}, "other list "+endpoint.name)
			if endpoint.exportPath != "" {
				w = doJSON(env.r, http.MethodGet, endpoint.exportPath+query, otherToken, nil)
				if w.Code != http.StatusOK {
					t.Fatalf("other export: %d %s", w.Code, w.Body.String())
				}
				records := parseRoomDimensionCSV(t, w.Body.String())
				got := map[string]bool{}
				for _, row := range records[1:] {
					if endpoint.exportRoomCol >= 0 && endpoint.exportRoomCol < len(row) {
						got[row[endpoint.exportRoomCol]] = true
					}
				}
				assertRoomDimensionSet(t, got, []string{"B1"}, "other export "+endpoint.name)
			}
		})
	}
}

func TestRoomsListExportFilterParity(t *testing.T) {
	env := setupEnv(t)
	create := func(roomNo, houseType, community, building, unit, floor string, tags []string) uint {
		t.Helper()
		w := env.do(http.MethodPost, "/api/rental/rooms", map[string]interface{}{
			"room_no": roomNo, "community": community, "building": building, "unit": unit, "floor": floor,
			"house_type": houseType, "tags": tags,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("create %s: %d %s", roomNo, w.Code, w.Body.String())
		}
		return uint(field(t, decodeBody(t, w), "data", "id").(float64))
	}
	r1 := create("R1", roomHouseTypeEstate, "C1", "B1", "U1", "F1", []string{"精装"})
	r2 := create("R2", roomHouseTypeRural, "C1", "B1", "U1", "F1", []string{"简装"})
	create("R3", roomHouseTypeEstate, "C2", "B2", "U2", "F2", []string{"精装"})
	if w := env.do(http.MethodPost, "/api/rental/tenants", map[string]interface{}{"room_id": r1, "name": "在租租户"}); w.Code != http.StatusOK {
		t.Fatalf("seed tenant: %d %s", w.Code, w.Body.String())
	}

	cases := []struct {
		name   string
		values url.Values
		want   []string
	}{
		{name: "keyword", values: url.Values{"keyword": {"R1"}}, want: []string{"R1"}},
		{name: "occupied", values: url.Values{"status": {"occupied"}}, want: []string{"R1"}},
		{name: "vacant", values: url.Values{"status": {"vacant"}}, want: []string{"R2", "R3"}},
		{name: "house type", values: url.Values{"house_type": {"rural"}}, want: []string{"R2"}},
		{name: "tag", values: url.Values{"tag": {"精装"}}, want: []string{"R1", "R3"}},
		{name: "community", values: url.Values{"community": {"C1"}}, want: []string{"R1", "R2"}},
		{name: "building", values: url.Values{"building": {"B1"}}, want: []string{"R1", "R2"}},
		{name: "unit", values: url.Values{"unit": {"U1"}}, want: []string{"R1", "R2"}},
		{name: "floor", values: url.Values{"floor": {"F1"}}, want: []string{"R1", "R2"}},
		{name: "room id", values: url.Values{"room_id": {itoa(r2)}}, want: []string{"R2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			query := tc.values.Encode()
			w := env.do(http.MethodGet, "/api/rental/rooms?"+query, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("list: %d %s", w.Code, w.Body.String())
			}
			items := env.items(decodeBody(t, w))
			assertRoomDimensionSet(t, roomDimensionListSet(items), tc.want, "list "+tc.name)

			w = env.do(http.MethodGet, "/api/rental/rooms/export?"+query, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("export: %d %s", w.Code, w.Body.String())
			}
			records := parseRoomDimensionCSV(t, w.Body.String())
			got := map[string]bool{}
			for _, row := range records[1:] {
				got[row[0]] = true
			}
			assertRoomDimensionSet(t, got, tc.want, "export "+tc.name)
		})
	}
}

func registerRoomDimensionUser(t *testing.T, env *testEnv, username string) (uint, string) {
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

func seedRoomDimensionFixtures(t *testing.T, env *testEnv, userID, ledgerID uint, prefix string) {
	t.Helper()
	specs := []Room{
		{RoomNo: prefix + "1", Community: "C1", Building: "B1", Unit: "U1", Floor: "F1"},
		{RoomNo: prefix + "2", Community: "C1", Building: "B1", Unit: "U2", Floor: "F2"},
		{RoomNo: prefix + "3", Community: "C1", Building: "B2", Unit: "U1", Floor: "F1"},
	}
	for i := range specs {
		room := specs[i]
		room.UserID = userID
		room.LedgerID = ledgerID
		if err := env.db.Create(&room).Error; err != nil {
			t.Fatal(err)
		}
		tenant := Tenant{UserID: userID, LedgerID: ledgerID, RoomID: room.ID, Name: "T-" + room.RoomNo, Active: true}
		if err := env.db.Create(&tenant).Error; err != nil {
			t.Fatal(err)
		}
		bill := Bill{
			UserID: userID, LedgerID: ledgerID, RoomID: room.ID, RoomNo: room.RoomNo, TenantName: tenant.Name,
			Period: "2026-11", Rent: 1000, Status: "unpaid",
		}
		if err := env.db.Create(&bill).Error; err != nil {
			t.Fatal(err)
		}
		if err := env.db.Create(&MeterRecord{UserID: userID, LedgerID: ledgerID, RoomID: room.ID, Period: "2026-11", Water: 10, Elec: 20, Gas: 30}).Error; err != nil {
			t.Fatal(err)
		}
		if err := env.db.Create(&Payment{UserID: userID, LedgerID: ledgerID, BillID: bill.ID, PaidAt: time.Date(2026, 11, 2, 12, 0, 0, 0, time.Local), Amount: 100, Items: "[]"}).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func roomDimensionListSet(items []interface{}) map[string]bool {
	set := map[string]bool{}
	for _, item := range items {
		if row, ok := item.(map[string]interface{}); ok {
			if roomNo, ok := row["room_no"].(string); ok {
				set[roomNo] = true
			}
		}
	}
	return set
}

func assertRoomDimensionSet(t *testing.T, got map[string]bool, want []string, label string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s rooms = %#v, want %#v", label, got, want)
	}
	for _, roomNo := range want {
		if !got[roomNo] {
			t.Fatalf("%s rooms = %#v, missing %s", label, got, roomNo)
		}
	}
}

func parseRoomDimensionCSV(t *testing.T, body string) [][]string {
	t.Helper()
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\ufeff")))
	records, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	return records
}
