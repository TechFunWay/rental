package rental

import (
	"gorm.io/gorm"

	"smallgo/server/database"
)

// 0.8.1（issue #7）：房源唯一键加入楼栋/单元。
//
// 老索引只按 (org_id, community, room_no)，导致「同小区、不同楼、房号相同」被误判为
// 「房号已存在」。这里删掉历史遗留的几版房源唯一索引，重建为
// (org_id, community, building, unit, room_no)——放宽键只会让原本被误挡的录入通过，
// 不会与既有数据冲突（老键比新键更严，老数据在新键下必然唯一）。
func init() {
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.8.0",
		Name:    "房源唯一键加入楼栋单元",
		NoTx:    true, // DDL：DROP/CREATE INDEX
		Upgrade: func(db *gorm.DB) error {
			for _, idx := range []string{
				"idx_rental_room_ledger_location",
				"idx_rental_room_user_no",
				"idx_rental_room_location",
			} {
				if err := db.Exec("DROP INDEX IF EXISTS " + idx).Error; err != nil {
					return err
				}
			}
			return db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_rental_room_ledger_location ON rooms(org_id, community, building, unit, room_no)").Error
		},
	})
}
