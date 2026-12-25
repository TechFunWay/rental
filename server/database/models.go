package database

import "time"

type User struct {
	ID       uint   `gorm:"primarykey"`
	Username string `gorm:"uniqueIndex;not null"`
	// DisplayName 是展示用昵称；为空时所有读取接口回退到 Username。
	// 不参与登录、权限或唯一性判断，旧账号无需数据迁移。
	DisplayName string
	Password    string `gorm:"not null"`
	Role        string `gorm:"default:user"`
	Status      int    `gorm:"default:1"`
	// IsSuper 是否**超级管理员**（2026-12-03 用户需求）。
	//
	// 角色体系从「admin 一刀切」细化为两级：
	//   - IsSuper=true：超级管理员。第一个注册的用户自动是超管；可以新增管理员、
	//     把普通用户提为管理员、给管理员分配细分权限、也可以收回；本身不受任何
	//     权限限制。
	//   - IsSuper=false + Role=admin：管理员。能做哪些管理操作由 AdminPerms 决定。
	//
	// 升级兼容：老库里所有 Role=admin 的账号在升级时自动置为 IsSuper=true
	// （见 user 包的 upgradeAdminToSuper），保证老管理员升级后不丢权限。
	IsSuper bool `gorm:"default:false;index"`
	// AdminPerms 管理员权限项（JSON 数组），如 ["users","configs","backup"]。
	//
	// 只对 Role=admin 且 IsSuper=false 的账号有意义；超管忽略此字段（拥有全部权限）。
	// 空数组 = 该管理员没有任何管理权限（等同被降权但仍是管理员角色）。
	AdminPerms  []string `gorm:"serializer:json"`
	APIKey      string
	AuthVersion uint `gorm:"not null;default:1"`
	// Phone 是注册时填写的手机号，**只作联系/认人用途**（管理员在用户列表里
	// 一眼看出谁是谁），不做唯一约束、不参与登录、不作为身份凭据。
	// 是否显示与是否必填由系统配置 register_phone_enabled / register_phone_required
	// 控制（见 rental/rental.go 的 registerConfigs）。
	Phone string
	// FnOSUserID is the NAS-local UID from the fnOS unified gateway. It is a
	// binding identifier, never an API token or credential.
	FnOSUserID   *uint `gorm:"uniqueIndex"`
	FnOSUsername string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// UserSession 记录「用户在应用里主动退出登录」这件事，而不是记录登录本身。
//
// 为什么需要它：飞牛网关域上服务端每个请求都能从 X-Trim-Userid 认出 NAS 用户，
// 于是只要 NAS 会话还在，就永远能隐式认回应用账号——本地登出会被下一次请求
// 重新认回来。第三方登录（QQ/微信）的常识是：授权只用来确定「你是哪个应用账号」，
// 应用自己的会话必须能独立退出。所以网关隐式认人之前先看这张表：
// 该用户主动登出后，网关身份不再自动换登录态，必须重新走一次显式登录
// （点「使用飞牛 NAS 登录」或输应用账号密码）。
type UserSession struct {
	UserID uint `gorm:"primarykey"`
	// Suppressed 为 true 表示该用户的网关隐式登录被抑制，直到他显式登录。
	Suppressed bool
	// SuppressedAt 是抑制发生的时间，仅用于排查。
	SuppressedAt time.Time
	UpdatedAt    time.Time
}

type SystemConfig struct {
	ID        uint   `gorm:"primarykey"`
	UserID    uint   `gorm:"default:0;uniqueIndex:idx_user_key"`
	Key       string `gorm:"not null;uniqueIndex:idx_user_key"`
	Value     string
	Public    bool `gorm:"default:false"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

type UpgradeRecord struct {
	ID         uint   `gorm:"primarykey"`
	Version    string `gorm:"not null;index"`
	Name       string
	UpgradedAt time.Time
}

// AuditLog records a security- or admin-relevant action for later review.
type AuditLog struct {
	ID         uint   `gorm:"primarykey"`
	UserID     uint   `gorm:"index"`
	Username   string `gorm:"index"`
	Action     string `gorm:"index;not null"`
	TargetType string `gorm:"index"`
	TargetID   uint
	Detail     string
	IP         string
	CreatedAt  time.Time `gorm:"index"`
}

type SecurityQuestion struct {
	ID        uint `gorm:"primarykey"`
	UserID    uint `gorm:"not null;uniqueIndex"`
	Question1 string
	Answer1   string
	Question2 string
	Answer2   string
	Question3 string
	Answer3   string
	// Items 保存自定义数量的安全问题（JSON 数组，答案同样为 bcrypt 哈希）。
	// 老数据没有这一列时回退到 Question1-3，最多 6 组；前 3 组同步写回老列，
	// 保证旧版本或旧客户端仍可读取与找回。
	Items     string `gorm:"type:text;default:''"`
	CreatedAt time.Time
	UpdatedAt time.Time
}
