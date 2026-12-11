package rental

import (
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type roomDimensionFilters struct {
	community string
	building  string
	unit      string
	floor     string
}

func roomDimensionFiltersFromQuery(c *gin.Context) roomDimensionFilters {
	return roomDimensionFilters{
		community: strings.TrimSpace(c.Query("community")),
		building:  strings.TrimSpace(c.Query("building")),
		unit:      strings.TrimSpace(c.Query("unit")),
		floor:     strings.TrimSpace(c.Query("floor")),
	}
}

func (f roomDimensionFilters) empty() bool {
	return f.community == "" && f.building == "" && f.unit == "" && f.floor == ""
}

func (f roomDimensionFilters) apply(query *gorm.DB) *gorm.DB {
	if f.community != "" {
		query = query.Where("community = ?", f.community)
	}
	if f.building != "" {
		query = query.Where("building = ?", f.building)
	}
	if f.unit != "" {
		query = query.Where("unit = ?", f.unit)
	}
	if f.floor != "" {
		query = query.Where("floor = ?", f.floor)
	}
	return query
}

// applyRoomDimensionFilters 统一房源维度筛选。roomIDColumn 为空表示 query 本身
// 就是 rooms 查询；否则按该列（如 room_id、bills.room_id）关联房源子查询。
// 所有非空维度取交集，房源子查询始终受当前可见台账限制。
func applyRoomDimensionFilters(db *gorm.DB, c *gin.Context, query *gorm.DB, roomIDColumn string) *gorm.DB {
	filters := roomDimensionFiltersFromQuery(c)
	if filters.empty() {
		return query
	}
	ledgerIDs := visibleLedgerIDs(c)
	if roomIDColumn == "" {
		if len(ledgerIDs) == 0 {
			return query.Where("1 = 0")
		}
		return filters.apply(query.Where("org_id IN ?", ledgerIDs))
	}

	roomQuery := db.Model(&Room{}).Select("id")
	if len(ledgerIDs) == 0 {
		roomQuery = roomQuery.Where("1 = 0")
	} else {
		roomQuery = roomQuery.Where("org_id IN ?", ledgerIDs)
	}
	roomQuery = filters.apply(roomQuery)
	return query.Where(roomIDColumn+" IN (?)", roomQuery)
}
