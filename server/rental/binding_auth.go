package rental

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	"smallgo/server/database"
	"smallgo/server/response"
	"smallgo/server/user"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const bindingCodeTTL = 15 * time.Minute

// createTenantBindingCode 只能由普通用户本人调用，生成/刷新 15 分钟一次性授权码。
func createTenantBindingCode(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid := c.GetUint("userID")
		var u database.User
		if err := db.First(&u, uid).Error; err != nil || u.Role != user.RoleUser {
			response.ErrorBadRequest(c, "仅普通用户可以生成租户关联授权码")
			return
		}
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			response.ErrorInternal(c, "生成授权码失败")
			return
		}
		code := hex.EncodeToString(raw[:])
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("user_id = ?", uid).Delete(&TenantBindingCode{}).Error; err != nil {
				return err
			}
			return tx.Create(&TenantBindingCode{UserID: uid, Code: code, ExpiresAt: time.Now().Add(bindingCodeTTL)}).Error
		})
		if err != nil {
			response.ErrorInternal(c, "保存授权码失败")
			return
		}
		response.Success(c, gin.H{"code": code, "expires_at": time.Now().Add(bindingCodeTTL).Format(time.RFC3339)})
	}
}

// authorizedBindingUser 校验一次性授权码并返回普通用户；消费与绑定同事务完成。
func authorizedBindingUser(tx *gorm.DB, code string, consume bool) (database.User, error) {
	var u database.User
	if len(code) < 16 {
		return u, errBindingAuthorization
	}
	var auth TenantBindingCode
	if err := tx.Where("code = ? AND expires_at > ?", code, time.Now()).First(&auth).Error; err != nil {
		return u, errBindingAuthorization
	}
	if err := tx.First(&u, auth.UserID).Error; err != nil || u.Role != user.RoleUser {
		return u, errBindingAuthorization
	}
	if consume {
		if err := tx.Delete(&auth).Error; err != nil {
			return u, err
		}
	}
	return u, nil
}
