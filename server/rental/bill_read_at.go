package rental

import (
	"smallgo/server/logger"

	"gorm.io/gorm"
)

// fillBillReadAt 从抄表台账回填账单响应里的实际抄表日期（YYYY-MM-DD）。
//
// 抄表日期的唯一真源是 meter_records.read_at（抄表记录页、集中抄表、抄表开票弹窗
// 写回的都是同一列），不在 bills 表另存快照，也绝不用账单 created_at 冒充：
// 房东可能 12 月 1 日上门抄表、12 月 5 日才录入系统，收据必须显示 12 月 1 日。
// 历史账单没有台账记录或未填日期时保持空串，由单据显示为「—」。
func fillBillReadAt(db *gorm.DB, bills []*Bill) {
	if db == nil || len(bills) == 0 {
		return
	}

	roomIDs := make([]uint, 0, len(bills))
	seenRooms := make(map[uint]struct{}, len(bills))
	for _, bill := range bills {
		if bill == nil || bill.RoomID == 0 {
			continue
		}
		if _, exists := seenRooms[bill.RoomID]; exists {
			continue
		}
		seenRooms[bill.RoomID] = struct{}{}
		roomIDs = append(roomIDs, bill.RoomID)
	}
	if len(roomIDs) == 0 {
		return
	}

	ledgerReady := ledgerColumnReady(db, "meter_records")
	type readAtKey struct {
		ledgerID uint
		roomID   uint
		period   string
	}
	readAtByKey := make(map[readAtKey]string, len(bills))
	// SQLite 单条语句参数上限 999：按房间分批查询，避免批量单据（最多 500 张）
	// 叠加账期条件后溢出。账期在内存里按 key 过滤，无需一并塞进 SQL。
	const roomChunk = 400
	for start := 0; start < len(roomIDs); start += roomChunk {
		end := start + roomChunk
		if end > len(roomIDs) {
			end = len(roomIDs)
		}
		query := db.Model(&MeterRecord{}).Where("room_id IN ?", roomIDs[start:end])
		if ledgerReady {
			query = query.Select("org_id", "room_id", "period", "read_at")
		} else {
			query = query.Select("room_id", "period", "read_at")
		}
		// 同房同账期理论上只有一条；历史脏数据按最新记录兜底。
		recs := make([]MeterRecord, 0)
		if err := query.Order("id DESC").Find(&recs).Error; err != nil {
			logger.Error("rental: 查询账单抄表日期失败: %v", err)
			return
		}
		for _, rec := range recs {
			ledgerID := uint(0)
			if ledgerReady {
				ledgerID = rec.LedgerID
			}
			key := readAtKey{ledgerID: ledgerID, roomID: rec.RoomID, period: rec.Period}
			if _, exists := readAtByKey[key]; exists {
				continue
			}
			readAtByKey[key] = rec.ReadAt
		}
	}

	for _, bill := range bills {
		if bill == nil {
			continue
		}
		ledgerID := uint(0)
		if ledgerReady {
			ledgerID = bill.LedgerID
		}
		bill.ReadAt = readAtByKey[readAtKey{ledgerID: ledgerID, roomID: bill.RoomID, period: bill.Period}]
	}
}
