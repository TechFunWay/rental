package rental

import (
	"errors"
	"strings"

	"smallgo/server/database"

	"gorm.io/gorm"
)

// BeforeCreate 在账单落库时补齐展示快照，避免各建账入口重复修改。
// UserID 仍保留为审计 ID；IssuerName/RoomLabel 只用于历史单据的稳定展示。
func (b *Bill) BeforeCreate(tx *gorm.DB) error {
	if b.IssuerName == "" {
		switch {
		case b.UserID == 0:
			b.IssuerName = "系统自动开单"
		default:
			var actor database.User
			err := tx.Select("id", "username", "display_name").First(&actor, b.UserID).Error
			if err == nil {
				b.IssuerName = strings.TrimSpace(actor.DisplayName)
				if b.IssuerName == "" {
					b.IssuerName = actor.Username
				}
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
	}

	if b.RoomLabel == "" && b.RoomID != 0 {
		var room Room
		err := tx.Select("id", "community", "building", "unit", "floor", "room_no").First(&room, b.RoomID).Error
		if err == nil {
			b.RoomLabel = roomLocationLabel(room)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	prepareBillEvidenceBeforeCreate(tx, b)
	return nil
}
