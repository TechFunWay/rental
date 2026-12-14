package user

// admin_perm_handlers.go — 超管/管理员授权的接口（2026-12-03 用户需求）。
//
// 接口分两类：
//   - 超管专属（/admin/admins/*）：设置超管、新增管理员、给管理员授权。只有
//     IsSuper=true 的账号能调，管理员调一律 403。
//   - 权限自述（/auth/admin-perms）：任何已登录账号都能读，前端据此决定
//     后台菜单显隐。

import (
	"encoding/json"
	"errors"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"smallgo/server/database"
	"smallgo/server/response"
)

// RegisterAdminPermRoutes 注册超管专属与权限自述路由。
func RegisterAdminPermRoutes(authGroup *gin.RouterGroup, adminGroup *gin.RouterGroup, db *gorm.DB) {
	// 权限自述：已登录即可读，前端据此决定后台菜单显隐。
	authGroup.GET("/auth/admin-perms", handleMyAdminPerms(db))

	// 超管专属。挂在 adminGroup 下（先过 RequireAdmin），再叠加超管校验。
	super := adminGroup.Group("/admins")
	super.Use(RequireSuperAdmin(db))
	super.PUT("/:id/super", handleSetSuper(db))
	super.PUT("/:id/perms", handleSetAdminPerms(db))
}

// RequireAdminPerm 要求当前账号拥有某项管理权限（超管恒通过）。
// 必须挂在 RequireAdmin 之后；非管理员在这里也会被拒（双保险）。
func RequireAdminPerm(db *gorm.DB, perm string) gin.HandlerFunc {
	return func(c *gin.Context) {
		u, ok := currentUser(db, c)
		if !ok || !HasAdminPerm(u, perm) {
			response.ErrorForbidden(c, "没有该管理权限")
			c.Abort()
			return
		}
		c.Next()
	}
}

// RequireSuperAdmin 只放行超级管理员。必须挂在 RequireAdmin 之后。
func RequireSuperAdmin(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u, ok := currentUser(db, c)
		if !ok || !IsSuperAdmin(u) {
			response.ErrorForbidden(c, "只有超级管理员可以执行此操作")
			c.Abort()
			return
		}
		c.Next()
	}
}

// currentUser 取当前登录用户。
func currentUser(db *gorm.DB, c *gin.Context) (*database.User, bool) {
	id := c.GetUint("userID")
	if id == 0 {
		return nil, false
	}
	var u database.User
	if err := db.First(&u, id).Error; err != nil {
		return nil, false
	}
	return &u, true
}

// handleMyAdminPerms 返回当前账号的管理权限（前端渲染后台菜单用）。
func handleMyAdminPerms(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u, ok := currentUser(db, c)
		if !ok {
			response.ErrorUnauthorized(c, "请先登录")
			return
		}
		// 权限列表统一返回 [] 而不是 null：前端会直接拿来做 includes 判定，
		// null 会让零权限管理员的侧栏与路由守卫抛异常。
		perms := normalizeAdminPerms(u.AdminPerms)
		response.Success(c, gin.H{
			"is_super": IsSuperAdmin(u),
			"is_admin": u.Role == RoleAdmin,
			"perms":    perms,
			"all":      AdminPermList(),
		})
	}
}

// handleSetSuper 设置/取消超级管理员。
//
// 保护规则：
//   - 不能取消自己（避免把自己锁在门外）；
//   - 不能取消最后一个超管（否则系统再无超管，谁也授不了权）。
func handleSetSuper(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Super bool `json:"super"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请求无效")
			return
		}
		targetID, ok := parseUserID(c)
		if !ok {
			return
		}
		self, _ := currentUser(db, c)

		err := db.Transaction(func(tx *gorm.DB) error {
			var target database.User
			if err := tx.First(&target, targetID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrUserNotFound
				}
				return err
			}
			if req.Super {
				// 提为超管：角色必须是 admin（普通用户要走「设为管理员」那一步）。
				if target.Role != RoleAdmin {
					return errors.New("请先把该用户设为管理员，再提升为超级管理员")
				}
				// 超管唯一意味着这是「转让」：目标必须处于启用状态，否则原超管被降级后
				// 系统再没有能登录管理后台的超管（停用/待审核账号一律 403）。
				if target.Status != 1 {
					return errors.New("目标账号未启用，不能设为超级管理员")
				}
				// 超级管理员唯一（2026-12-12 用户明确「超级管理员只能一个」）：
				// 提升新人时，把原来的超管降为普通管理员并清空其细分权限，
				// 保证系统里任何时刻只有一个超管。
				if err := tx.Model(&database.User{}).
					Where("id <> ? AND is_super = ?", target.ID, true).
					Updates(map[string]interface{}{"is_super": false, "admin_perms": "[]"}).Error; err != nil {
					return err
				}
				return tx.Model(&database.User{}).Where("id = ?", target.ID).
					Update("is_super", true).Error
			}
			// 取消超管。
			if self != nil && target.ID == self.ID {
				return errors.New("不能取消自己的超级管理员身份")
			}
			if !target.IsSuper {
				return nil // 本来就不是，幂等
			}
			n, err := countActiveSuperAdmins(tx)
			if err != nil {
				return err
			}
			if target.Status == 1 && n <= 1 {
				return ErrLastSuper
			}
			// 从超管降回管理员时清空旧权限，避免取消超管身份后立刻继承之前
			// 残留的授权；需要哪些权限再由超管显式勾选。
			return tx.Model(&database.User{}).Where("id = ?", target.ID).
				Updates(map[string]interface{}{"is_super": false, "admin_perms": "[]"}).Error
		})
		if err != nil {
			if errors.Is(err, ErrUserNotFound) {
				response.ErrorNotFound(c, "用户不存在")
				return
			}
			response.ErrorBadRequest(c, err.Error())
			return
		}
		response.Success(c, nil)
	}
}

// handleSetAdminPerms 给管理员分配细分权限。
//
// 只能给「已经是管理员」的账号授权；超管忽略权限列表（恒有全部权限），
// 所以对超管调用本接口会提示不需要。
func handleSetAdminPerms(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Perms []string `json:"perms"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "请求无效")
			return
		}
		targetID, ok := parseUserID(c)
		if !ok {
			return
		}
		perms := normalizeAdminPerms(req.Perms)
		err := db.Transaction(func(tx *gorm.DB) error {
			var target database.User
			if err := tx.First(&target, targetID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrUserNotFound
				}
				return err
			}
			if target.Role != RoleAdmin {
				return errors.New("该用户不是管理员，请先设为管理员")
			}
			if target.IsSuper {
				return errors.New("超级管理员拥有全部权限，无需单独授权")
			}
			// serializer:json 的列要用字符串写，与 rental 的台账权限同口径。
			stored, err := json.Marshal(perms)
			if err != nil {
				return err
			}
			return tx.Model(&database.User{}).Where("id = ?", target.ID).
				Update("admin_perms", string(stored)).Error
		})
		if err != nil {
			if errors.Is(err, ErrUserNotFound) {
				response.ErrorNotFound(c, "用户不存在")
				return
			}
			response.ErrorBadRequest(c, err.Error())
			return
		}
		response.Success(c, gin.H{"perms": perms})
	}
}
