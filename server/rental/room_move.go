// room_move.go — 房源跨台账移动：把自己有权限的房源挪到另一个共同台账下。
//
// 为什么不能只改 rooms.org_id：房源是全应用的聚合根——租户与住户成员、抄表台账与
// 抄表照片、账单与收款、账单明细、退租结算单、自定义订单来源、合同与资料附件、
// 房间照片、待审的入住申请都挂在它下面，
// 而且**文件在盘上是按台账分目录存的**（attachments/ledger-<id>/…，读取时按前缀
// 校验归属）。只改房源那一行，结果是：租户/账单留在旧台账（列表里房子没了、账还在），
// 附件读取全 404。所以这是一次「整簇数据 + 磁盘文件」的迁移。
//
// 权限口径（与既有语义对齐）：
//   - 移出旧台账 = 删除口径 → 旧台账的「房源」模块要**完全档**；
//   - 移入新台账 = 新建口径 → 新台账的「房源」模块要**操作档**；
//   - 目标必须是**共同台账**（个人台账是默认隔离区，不能作为归属迁移的目标）；
//   - 两处判定都落在对象/目标台账上，不看本次请求带的 ?ledger_id=。
//
// 一致性策略：**先搬文件、再提交数据库**。搬文件阶段任一步失败就把已搬的挪回去；
// 数据库事务失败同样回滚文件。这样不会出现「库指向新目录、文件还在旧目录」。
package rental

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"smallgo/server/apps"
	"smallgo/server/audit"
	"smallgo/server/response"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var (
	roomMoveMu sync.Mutex

	errRoomMoveStateChanged = errors.New("房源台账已变化，请刷新后重试")
	errRoomMoveSharedMeter  = errors.New("房源关联了共用自定义表，请先解除共用关系再移动")
)

func init() {
	// 每次启动都检查一次持久化迁移日志：进程可能在文件已搬、数据库尚未提交时退出。
	// 该检查挂在 App.Migrate 上，放在 AutoMigrate/RunUpgrades 之后，无需改框架启动器。
	apps.Register(apps.App{
		Name: "rental_room_move_recovery",
		Migrate: func(db *gorm.DB) error {
			return recoverRoomMoveJournal(db)
		},
	})
}

type roomMoveRequest struct {
	TargetLedgerID uint `json:"target_ledger_id"`
}

func setupRoomMoveRoutes(api *gin.RouterGroup, db *gorm.DB) {
	api.POST("/rental/rooms/:id/move", requireLedgerModule(db, ModuleRooms, PermFull), handleRoomMove(db))
}

func handleRoomMove(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		room, ok := findUserRoom(db, c)
		if !ok {
			return
		}
		// 移出旧台账：按删除口径要求完全档，且必须判在房源真正所属的台账上。
		if !requireLedgerWrite(db, c, room.LedgerID, ModuleRooms, PermFull) {
			return
		}
		var req roomMoveRequest
		if err := c.ShouldBindJSON(&req); err != nil || req.TargetLedgerID == 0 {
			response.ErrorBadRequest(c, "请选择要移动到的目标台账")
			return
		}
		if req.TargetLedgerID == room.LedgerID {
			response.ErrorBadRequest(c, "房源已经在目标台账里")
			return
		}
		target, ok := loadSharedLedgerForMove(db, c, req.TargetLedgerID)
		if !ok {
			return
		}
		// 移入新台账：按新建口径判操作档。
		if permRank[ledgerPerms(db, c.GetUint("userID"), target.ID)[ModuleRooms]] < permRank[PermEdit] {
			response.ErrorForbidden(c, "你在目标台账里没有「房源」模块的操作权限，请联系该台账管理者")
			return
		}

		var source Ledger
		if err := db.First(&source, room.LedgerID).Error; err != nil {
			response.ErrorInternal(c, "源台账加载失败："+err.Error())
			return
		}

		counts, err := moveRoomToLedger(db, room, target.ID)
		if err != nil {
			if errors.Is(err, errRoomMoveStateChanged) || errors.Is(err, errRoomMoveSharedMeter) {
				response.ErrorBadRequest(c, err.Error())
				return
			}
			response.ErrorInternal(c, "移动房源失败："+err.Error())
			return
		}
		audit.Log(db, c, "rental_room_move", "room", room.ID, fmt.Sprintf(
			"房源 %s 从台账「%s」移动到「%s」（租户 %d、成员 %d、租户特殊费用 %d、账单 %d、明细 %d、抄表 %d、结算 %d/%d、订单来源 %d、订单收款幂等 %d、账单收款幂等 %d、物品 %d、物品照片 %d、续租 %d、变更申请 %d、自定义表 %d、附件 %d）",
			room.RoomNo, source.Name, target.Name,
			counts["tenants"], counts["members"], counts["tenant_fee_items"], counts["bills"], counts["bill_items"], counts["meter_records"],
			counts["checkout_settlements"], counts["checkout_settlement_items"], counts["custom_order_sources"], counts["custom_order_payment_requests"], counts["bill_payment_requests"],
			counts["room_items"], counts["room_item_photos"], counts["lease_renewals"], counts["change_requests"], counts["custom_meters"],
			counts["contracts"]+counts["attachments"]+counts["room_photos"]+counts["meter_photos"]))
		response.Success(c, gin.H{
			"room_id":          room.ID,
			"target_ledger_id": target.ID,
			"counts":           counts,
		})
	}
}

// loadSharedLedgerForMove 取目标台账并校验：必须存在、调用者是成员、且是共同台账。
// 三种情况各回各的错，别让用户只看到一句「数据不存在」。
func loadSharedLedgerForMove(db *gorm.DB, c *gin.Context, id uint) (*Ledger, bool) {
	var l Ledger
	if err := db.First(&l, id).Error; err != nil {
		response.ErrorBadRequest(c, "目标台账不存在")
		return nil, false
	}
	if !containsLedger(activeLedgerIDsOrNil(db, c.GetUint("userID")), l.ID) {
		response.ErrorForbidden(c, "你不是目标台账的成员")
		return nil, false
	}
	if l.Kind != LedgerKindShared {
		response.ErrorBadRequest(c, "只能把房源移动到共同台账")
		return nil, false
	}
	return &l, true
}

// movedFile 记录一次文件的搬迁，用于失败回滚。
type movedFile struct{ from, to string }

const (
	roomMoveJournalVersion  = 1
	roomMoveJournalName     = ".room-move-journal.json"
	roomMoveRootAttachments = "attachments"
	roomMoveRootContracts   = "contracts"
)

// roomMoveJournalFile 是一次文件搬迁的持久化计划。From/To 都是相对存储根目录的路径，
// 不落绝对路径，数据目录整体搬迁后日志仍可读。
type roomMoveJournalFile struct {
	Root      string `json:"root"`
	From      string `json:"from"`
	To        string `json:"to"`
	Completed bool   `json:"completed"`
}

// roomMoveJournal 在搬第一个文件前落盘。进程退出后依据 rooms.org_id 判断应回滚还是收尾：
// SQLite 事务要么全提交要么全回滚，因此房源仍在旧台账就把文件搬回，已到目标台账就校验文件。
type roomMoveJournal struct {
	Version        int                   `json:"version"`
	MoveID         string                `json:"move_id"`
	RoomID         uint                  `json:"room_id"`
	OldLedgerID    uint                  `json:"old_ledger_id"`
	TargetLedgerID uint                  `json:"target_ledger_id"`
	Files          []roomMoveJournalFile `json:"files"`
	UpdatedAt      time.Time             `json:"updated_at"`
}

type roomMoveFilePlan struct {
	oldLedger uint
	newLedger uint
	files     []roomMoveJournalFile
	bySource  map[string]int
}

func newRoomMoveFilePlan(oldLedger, newLedger uint) *roomMoveFilePlan {
	return &roomMoveFilePlan{
		oldLedger: oldLedger,
		newLedger: newLedger,
		bySource:  make(map[string]int),
	}
}

func roomMoveRootDir(root string) string {
	switch root {
	case roomMoveRootAttachments:
		return attachmentsDir()
	case roomMoveRootContracts:
		return contractsDir()
	default:
		return ""
	}
}

func roomMoveAbsPath(root, rel string) string {
	return filepath.Join(roomMoveRootDir(root), filepath.FromSlash(rel))
}

func withinRoomMoveRoot(root, abs string) bool {
	base := roomMoveRootDir(root)
	if base == "" {
		return false
	}
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	targetAbs, err := filepath.Abs(abs)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// roomMoveTargetRel 计算文件的新相对路径。带别的台账前缀的历史异常路径无法安全判断归属，明确阻断。
func roomMoveTargetRel(oldLedger, newLedger uint, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", nil
	}
	rel = filepath.ToSlash(rel)
	local := filepath.FromSlash(rel)
	if filepath.IsAbs(local) {
		return "", fmt.Errorf("附件路径必须是相对路径")
	}
	clean := filepath.Clean(local)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("附件路径越界")
	}
	rel = filepath.ToSlash(clean)
	oldPrefix := fmt.Sprintf("ledger-%d/", oldLedger)
	switch {
	case strings.HasPrefix(rel, oldPrefix):
		return fmt.Sprintf("ledger-%d/%s", newLedger, strings.TrimPrefix(rel, oldPrefix)), nil
	case otherLedgerPrefix(rel):
		return "", fmt.Errorf("附件路径属于其他台账，拒绝迁移：%s", rel)
	default:
		// 老布局没有 ledger 前缀，搬进目标台账目录，避免新台账按前缀校验时 404。
		return fmt.Sprintf("ledger-%d/%s", newLedger, rel), nil
	}
}

// add 预检并加入一份文件搬迁计划；同一文件被多行引用时只搬一次。
func (p *roomMoveFilePlan) add(root, rel string) (string, error) {
	target, err := roomMoveTargetRel(p.oldLedger, p.newLedger, rel)
	if err != nil {
		return "", err
	}
	if target == rel {
		return rel, nil
	}
	src := roomMoveAbsPath(root, rel)
	if !withinRoomMoveRoot(root, src) {
		return "", fmt.Errorf("附件源路径越界")
	}
	if !fileExists(src) {
		// 历史脏数据：文件本来就不在，保持原路径，不因为搬家再把记录改坏。
		return rel, nil
	}
	dst := roomMoveAbsPath(root, target)
	if !withinRoomMoveRoot(root, dst) {
		return "", fmt.Errorf("附件目标路径越界")
	}
	if fileExists(dst) {
		return "", fmt.Errorf("目标附件已存在，拒绝覆盖：%s", dst)
	}
	key := root + "\x00" + rel
	if idx, ok := p.bySource[key]; ok {
		return p.files[idx].To, nil
	}
	p.bySource[key] = len(p.files)
	p.files = append(p.files, roomMoveJournalFile{Root: root, From: rel, To: target})
	return target, nil
}

func roomMoveJournalPath() string {
	return filepath.Join(attachmentsDir(), roomMoveJournalName)
}

// writeRoomMoveJournal 用同目录临时文件 + fsync + rename 原子替换，避免日志本身只写半截。
func writeRoomMoveJournal(journal *roomMoveJournal) error {
	if journal == nil {
		return nil
	}
	journal.UpdatedAt = time.Now()
	data, err := json.MarshalIndent(journal, "", "  ")
	if err != nil {
		return err
	}
	path := roomMoveJournalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("创建迁移日志目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".room-move-journal-*.tmp")
	if err != nil {
		return fmt.Errorf("创建迁移日志临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写入迁移日志失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("同步迁移日志失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭迁移日志失败: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("替换迁移日志失败: %w", err)
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("打开迁移日志目录失败: %w", err)
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("同步迁移日志目录失败: %w", err)
	}
	return nil
}

func loadRoomMoveJournal() (*roomMoveJournal, error) {
	data, err := os.ReadFile(roomMoveJournalPath())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取迁移日志失败: %w", err)
	}
	var journal roomMoveJournal
	if err := json.Unmarshal(data, &journal); err != nil {
		return nil, fmt.Errorf("迁移日志不是合法 JSON: %w", err)
	}
	return &journal, nil
}

func validateRoomMoveJournal(journal *roomMoveJournal) error {
	if journal.Version != roomMoveJournalVersion {
		return fmt.Errorf("不支持的日志版本 %d", journal.Version)
	}
	if journal.RoomID == 0 || journal.TargetLedgerID == 0 {
		return fmt.Errorf("日志缺少房源或目标台账 ID")
	}
	if journal.OldLedgerID == journal.TargetLedgerID {
		return fmt.Errorf("日志的源台账与目标台账相同")
	}
	seen := make(map[string]bool, len(journal.Files))
	for _, file := range journal.Files {
		if roomMoveRootDir(file.Root) == "" {
			return fmt.Errorf("日志包含未知存储根 %q", file.Root)
		}
		if file.From == "" || file.To == "" || file.From == file.To {
			return fmt.Errorf("日志包含无效文件路径")
		}
		target, err := roomMoveTargetRel(journal.OldLedgerID, journal.TargetLedgerID, file.From)
		if err != nil {
			return err
		}
		if target != file.To {
			return fmt.Errorf("日志文件 %q 的目标路径与台账不匹配", file.From)
		}
		if !withinRoomMoveRoot(file.Root, roomMoveAbsPath(file.Root, file.From)) ||
			!withinRoomMoveRoot(file.Root, roomMoveAbsPath(file.Root, file.To)) {
			return fmt.Errorf("日志文件路径越界")
		}
		key := file.Root + "\x00" + file.From
		if seen[key] {
			return fmt.Errorf("日志包含重复文件 %q", file.From)
		}
		seen[key] = true
	}
	return nil
}

func removeRoomMoveJournal() error {
	err := os.Remove(roomMoveJournalPath())
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// moveRoomMoveFile 执行或确认一次搬迁。源不在、目标在视为已完成，支持崩溃恢复重入。
func moveRoomMoveFile(file roomMoveJournalFile, forward bool) error {
	fromRel, toRel := file.From, file.To
	if !forward {
		fromRel, toRel = toRel, fromRel
	}
	from := roomMoveAbsPath(file.Root, fromRel)
	to := roomMoveAbsPath(file.Root, toRel)
	if !withinRoomMoveRoot(file.Root, from) || !withinRoomMoveRoot(file.Root, to) {
		return fmt.Errorf("迁移文件路径越界")
	}
	fromExists, toExists := fileExists(from), fileExists(to)
	switch {
	case fromExists && !toExists:
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return fmt.Errorf("创建附件目录失败: %w", err)
		}
		if err := os.Rename(from, to); err != nil {
			// 源与目标始终位于同一存储根，rename 不会跨文件系统；失败时直接保留日志，
			// 绝不能退化成可能覆盖并发创建的 copyFile。
			return fmt.Errorf("移动附件文件失败: %w", err)
		}
	case !fromExists && toExists:
		return nil
	case !fromExists && !toExists:
		return fmt.Errorf("迁移文件丢失：%s", from)
	default:
		return fmt.Errorf("迁移文件状态不明确，源和目标同时存在：%s", from)
	}
	return nil
}

func rollbackRoomMoveFiles(files []roomMoveJournalFile) error {
	var failures []string
	for i := len(files) - 1; i >= 0; i-- {
		if err := moveRoomMoveFile(files[i], false); err != nil {
			failures = append(failures, err.Error())
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%s", strings.Join(failures, "；"))
	}
	return nil
}

func finalizeRoomMoveFiles(files []roomMoveJournalFile) error {
	for _, file := range files {
		if err := moveRoomMoveFile(file, true); err != nil {
			return err
		}
	}
	return nil
}

// recoverRoomMoveJournal 在启动和下一次迁移前调用。无法判断数据库状态或文件状态时保留日志并报错，
// 让启动器明确阻断，而不是静默留下跨台账孤儿。
func recoverRoomMoveJournal(db *gorm.DB) error {
	journal, err := loadRoomMoveJournal()
	if err != nil {
		return fmt.Errorf("房源迁移日志损坏，已阻止启动（%s）: %w", roomMoveJournalPath(), err)
	}
	if journal == nil {
		return nil
	}
	if err := validateRoomMoveJournal(journal); err != nil {
		return fmt.Errorf("房源迁移日志损坏，已阻止启动（%s）: %w", roomMoveJournalPath(), err)
	}
	var room Room
	if err := db.First(&room, journal.RoomID).Error; err != nil {
		return fmt.Errorf("无法确认迁移日志中的房源状态，已阻止启动（%s）: %w", roomMoveJournalPath(), err)
	}
	switch room.LedgerID {
	case journal.OldLedgerID:
		err = rollbackRoomMoveFiles(journal.Files)
	case journal.TargetLedgerID:
		err = finalizeRoomMoveFiles(journal.Files)
	default:
		return fmt.Errorf("房源 %d 当前台账 %d 与迁移日志 %d/%d 均不匹配，已阻止启动（%s）",
			journal.RoomID, room.LedgerID, journal.OldLedgerID, journal.TargetLedgerID, roomMoveJournalPath())
	}
	if err != nil {
		return fmt.Errorf("房源迁移恢复失败，日志保留在 %s: %w", roomMoveJournalPath(), err)
	}
	if err := removeRoomMoveJournal(); err != nil {
		return fmt.Errorf("房源迁移已恢复，但清理日志失败（%s）: %w", roomMoveJournalPath(), err)
	}
	return nil
}

// withImmediateTransaction 在 SQLite 申请写锁后再读 ID，避免并发插入落在快照之后、更新之前。
// db.Connection 会独占一条连接，手工 BEGIN IMMEDIATE 后所有读写都走同一连接。
func withImmediateTransaction(db *gorm.DB, fn func(tx *gorm.DB) error) error {
	return db.Connection(func(tx *gorm.DB) error {
		tx = tx.Session(&gorm.Session{SkipDefaultTransaction: true})
		if err := tx.Exec("BEGIN IMMEDIATE").Error; err != nil {
			return err
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Exec("ROLLBACK").Error
			}
		}()
		if err := fn(tx); err != nil {
			return err
		}
		if err := tx.Exec("COMMIT").Error; err != nil {
			return err
		}
		committed = true
		return nil
	})
}

// moveRoomToLedger 把一间房及其名下全部业务数据迁到目标台账（库 + 盘）。
// 返回给前端的件数统计。任何一步失败都尽量回到原状。
func moveRoomToLedger(db *gorm.DB, room *Room, targetLedgerID uint) (map[string]int, error) {
	if db == nil || room == nil {
		return nil, fmt.Errorf("房源或数据库为空")
	}
	roomMoveMu.Lock()
	defer roomMoveMu.Unlock()

	var counts map[string]int
	var journal *roomMoveJournal
	err := withImmediateTransaction(db, func(tx *gorm.DB) error {
		// 上一个进程若在文件已搬、DB 未提交时退出，先按数据库真实状态恢复。
		if err := recoverRoomMoveJournal(tx); err != nil {
			return err
		}
		var current Room
		if err := tx.First(&current, room.ID).Error; err != nil {
			return err
		}
		if current.LedgerID != room.LedgerID {
			return errRoomMoveStateChanged
		}
		if current.LedgerID == targetLedgerID {
			return fmt.Errorf("房源已经在目标台账里")
		}
		var err error
		counts, journal, err = moveRoomToLedgerTx(tx, &current, targetLedgerID)
		return err
	})
	if err != nil {
		if journal != nil {
			if rollbackErr := rollbackRoomMoveFiles(journal.Files); rollbackErr != nil {
				return nil, fmt.Errorf("%w；回滚已搬迁文件失败: %v", err, rollbackErr)
			}
			if removeErr := removeRoomMoveJournal(); removeErr != nil {
				return nil, fmt.Errorf("%w；清理迁移日志失败: %v", err, removeErr)
			}
		}
		return nil, err
	}
	if journal != nil {
		// 数据库已提交：这里只做文件收尾。若失败，保留日志让下次启动继续收尾。
		if err := finalizeRoomMoveFiles(journal.Files); err != nil {
			return nil, fmt.Errorf("数据库已提交，但文件校验失败，迁移日志保留在 %s: %w", roomMoveJournalPath(), err)
		}
		if err := removeRoomMoveJournal(); err != nil {
			return nil, fmt.Errorf("数据库已提交，但清理迁移日志失败（%s）: %w", roomMoveJournalPath(), err)
		}
	}
	return counts, nil
}

func moveRoomToLedgerTx(tx *gorm.DB, room *Room, targetLedgerID uint) (map[string]int, *roomMoveJournal, error) {
	oldLedger := room.LedgerID

	// ---------- 1. 在 BEGIN IMMEDIATE 内取齐父表 ID ----------
	var tenants []Tenant
	if err := tx.Where("room_id = ?", room.ID).Find(&tenants).Error; err != nil {
		return nil, nil, err
	}
	tenantIDs := make([]uint, 0, len(tenants))
	for _, tenant := range tenants {
		tenantIDs = append(tenantIDs, tenant.ID)
	}

	var bills []Bill
	if err := tx.Where("room_id = ?", room.ID).Find(&bills).Error; err != nil {
		return nil, nil, err
	}
	billIDs := make([]uint, 0, len(bills))
	for _, bill := range bills {
		billIDs = append(billIDs, bill.ID)
	}

	settlementIDs := make([]uint, 0)
	if len(tenantIDs) > 0 {
		if err := tx.Model(&CheckoutSettlement{}).Where("tenant_id IN ?", tenantIDs).
			Pluck("id", &settlementIDs).Error; err != nil {
			return nil, nil, err
		}
	}

	var roomItems []RoomItem
	if err := tx.Where("room_id = ?", room.ID).Find(&roomItems).Error; err != nil {
		return nil, nil, err
	}
	roomItemIDs := make([]uint, 0, len(roomItems))
	for _, item := range roomItems {
		roomItemIDs = append(roomItemIDs, item.ID)
	}

	// 一房一表随房迁移；共用表跨多间房，不能整体改台账，明确阻断避免把别人的分摊搬走。
	var customMeters []CustomMeter
	if err := tx.Where("room_id = ? OR room_id = 0", room.ID).Find(&customMeters).Error; err != nil {
		return nil, nil, err
	}
	customMeterIDs := make([]uint, 0, len(customMeters))
	for _, meter := range customMeters {
		if meter.RoomID == room.ID {
			customMeterIDs = append(customMeterIDs, meter.ID)
			continue
		}
		if meter.RoomID == 0 && containsUint(meter.RoomIDs, room.ID) {
			return nil, nil, errRoomMoveSharedMeter
		}
	}

	// ---------- 2. 取齐文件路径 ----------
	type fileRow struct {
		ID       uint
		FilePath string
	}
	type tenantApplicationFileRow struct {
		ID      uint
		IdPhoto string
	}
	type roomApplicationFileRow struct {
		ID     uint
		Photos string
	}
	type changePhotoRow struct {
		ID        uint
		NewPhotos string
	}

	var contractRows, attachmentRows, roomPhotoRows, meterPhotoRows, roomItemPhotoRows []fileRow
	var tenantApplicationRows []tenantApplicationFileRow
	var roomApplicationRows []roomApplicationFileRow
	var changeRows []changePhotoRow
	if len(tenantIDs) > 0 {
		if err := tx.Model(&Contract{}).Select("id", "file_path").
			Where("tenant_id IN ?", tenantIDs).Scan(&contractRows).Error; err != nil {
			return nil, nil, err
		}
		if err := tx.Model(&TenantAttachment{}).Select("id", "file_path").
			Where("tenant_id IN ?", tenantIDs).Scan(&attachmentRows).Error; err != nil {
			return nil, nil, err
		}
		if err := tx.Model(&TenantChangeRequest{}).Select("id", "new_photos").
			Where("tenant_id IN ?", tenantIDs).Scan(&changeRows).Error; err != nil {
			return nil, nil, err
		}
	}
	if err := tx.Model(&RoomPhoto{}).Select("id", "file_path").
		Where("room_id = ?", room.ID).Scan(&roomPhotoRows).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Model(&MeterPhoto{}).Select("id", "file_path").
		Where("room_id = ?", room.ID).Scan(&meterPhotoRows).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Model(&TenantApplication{}).Select("id", "id_photo").
		Where("room_id = ?", room.ID).Scan(&tenantApplicationRows).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Model(&RoomApplication{}).Select("id", "photos").
		Where("room_id = ?", room.ID).Scan(&roomApplicationRows).Error; err != nil {
		return nil, nil, err
	}
	if len(roomItemIDs) > 0 {
		if err := tx.Model(&RoomItemPhoto{}).Select("id", "file_path").
			Where("room_item_id IN ?", roomItemIDs).Scan(&roomItemPhotoRows).Error; err != nil {
			return nil, nil, err
		}
	}

	// ---------- 3. 预检全部文件并写持久化迁移日志 ----------
	plan := newRoomMoveFilePlan(oldLedger, targetLedgerID)
	newContractPath := make(map[uint]string, len(contractRows))
	newAttachmentPath := make(map[uint]string, len(attachmentRows))
	newRoomPhotoPath := make(map[uint]string, len(roomPhotoRows))
	newMeterPhotoPath := make(map[uint]string, len(meterPhotoRows))
	newRoomItemPhotoPath := make(map[uint]string, len(roomItemPhotoRows))
	newTenantApplicationPhoto := make(map[uint]string, len(tenantApplicationRows))
	newRoomApplicationPhotos := make(map[uint][]string, len(roomApplicationRows))
	newChangePhotos := make(map[uint][]string, len(changeRows))

	addFileRows := func(rows []fileRow, root string, store map[uint]string) error {
		for _, row := range rows {
			newRel, err := plan.add(root, row.FilePath)
			if err != nil {
				return err
			}
			store[row.ID] = newRel
		}
		return nil
	}
	for _, job := range []struct {
		rows  []fileRow
		root  string
		store map[uint]string
	}{
		{contractRows, roomMoveRootContracts, newContractPath},
		{attachmentRows, roomMoveRootAttachments, newAttachmentPath},
		{roomPhotoRows, roomMoveRootAttachments, newRoomPhotoPath},
		{meterPhotoRows, roomMoveRootAttachments, newMeterPhotoPath},
		{roomItemPhotoRows, roomMoveRootAttachments, newRoomItemPhotoPath},
	} {
		if err := addFileRows(job.rows, job.root, job.store); err != nil {
			return nil, nil, err
		}
	}
	for _, row := range tenantApplicationRows {
		newRel, err := plan.add(roomMoveRootAttachments, row.IdPhoto)
		if err != nil {
			return nil, nil, err
		}
		newTenantApplicationPhoto[row.ID] = newRel
	}
	for _, row := range roomApplicationRows {
		photos := roomApplyPhotos(row.Photos)
		newPhotos := make([]string, len(photos))
		for i, rel := range photos {
			newRel, err := plan.add(roomMoveRootAttachments, rel)
			if err != nil {
				return nil, nil, err
			}
			newPhotos[i] = newRel
		}
		newRoomApplicationPhotos[row.ID] = newPhotos
	}
	for _, row := range changeRows {
		photos := make([]string, 0)
		if strings.TrimSpace(row.NewPhotos) != "" {
			if err := json.Unmarshal([]byte(row.NewPhotos), &photos); err != nil {
				return nil, nil, fmt.Errorf("租户变更申请 %d 的照片路径损坏: %w", row.ID, err)
			}
		}
		newPhotos := make([]string, len(photos))
		for i, rel := range photos {
			newRel, err := plan.add(roomMoveRootAttachments, rel)
			if err != nil {
				return nil, nil, err
			}
			newPhotos[i] = newRel
		}
		newChangePhotos[row.ID] = newPhotos
	}

	counts := map[string]int{
		"tenants":          len(tenantIDs),
		"bills":            len(billIDs),
		"contracts":        len(contractRows),
		"attachments":      len(attachmentRows),
		"room_photos":      len(roomPhotoRows),
		"meter_photos":     len(meterPhotoRows),
		"room_item_photos": len(roomItemPhotoRows),
		"change_requests":  len(changeRows),
		"custom_meters":    len(customMeterIDs),
	}

	var journal *roomMoveJournal
	if len(plan.files) > 0 {
		journal = &roomMoveJournal{
			Version:        roomMoveJournalVersion,
			MoveID:         fmt.Sprintf("room-%d-%d", room.ID, time.Now().UnixNano()),
			RoomID:         room.ID,
			OldLedgerID:    oldLedger,
			TargetLedgerID: targetLedgerID,
			Files:          plan.files,
		}
		if err := writeRoomMoveJournal(journal); err != nil {
			return nil, nil, err
		}
		for i := range plan.files {
			if err := moveRoomMoveFile(plan.files[i], true); err != nil {
				return counts, journal, err
			}
			plan.files[i].Completed = true
			journal.Files = plan.files
			if err := writeRoomMoveJournal(journal); err != nil {
				return counts, journal, err
			}
		}
	}

	// ---------- 4. 同一事务内迁移整簇数据库记录 ----------
	move := func(key string, model interface{}, where string, args ...interface{}) error {
		result := tx.Model(model).Where(where, args...).Update("org_id", targetLedgerID)
		if result.Error != nil {
			return result.Error
		}
		if key != "" {
			counts[key] = int(result.RowsAffected)
		}
		return nil
	}
	if err := tx.Model(&Room{}).Where("id = ?", room.ID).Update("org_id", targetLedgerID).Error; err != nil {
		return counts, journal, err
	}
	if err := move("", &RoomPhoto{}, "room_id = ?", room.ID); err != nil {
		return counts, journal, err
	}
	if err := move("meter_records", &MeterRecord{}, "room_id = ?", room.ID); err != nil {
		return counts, journal, err
	}
	if err := move("", &MeterPhoto{}, "room_id = ?", room.ID); err != nil {
		return counts, journal, err
	}
	if err := move("room_items", &RoomItem{}, "room_id = ?", room.ID); err != nil {
		return counts, journal, err
	}
	if err := move("", &Tenant{}, "room_id = ?", room.ID); err != nil {
		return counts, journal, err
	}
	if err := move("applications", &TenantApplication{}, "room_id = ?", room.ID); err != nil {
		return counts, journal, err
	}
	if err := move("room_applications", &RoomApplication{}, "room_id = ?", room.ID); err != nil {
		return counts, journal, err
	}
	if err := move("", &Bill{}, "room_id = ?", room.ID); err != nil {
		return counts, journal, err
	}
	if len(billIDs) > 0 {
		if err := move("bill_items", &BillItem{}, "bill_id IN ?", billIDs); err != nil {
			return counts, journal, err
		}
		if err := move("custom_order_sources", &CustomOrderSource{},
			"(source_bill_id IN ? OR custom_order_bill_id IN ?)", billIDs, billIDs); err != nil {
			return counts, journal, err
		}
	}
	if len(tenantIDs) > 0 {
		if err := move("tenant_fee_items", &TenantFeeItem{}, "tenant_id IN ?", tenantIDs); err != nil {
			return counts, journal, err
		}
		if err := move("checkout_settlements", &CheckoutSettlement{}, "tenant_id IN ?", tenantIDs); err != nil {
			return counts, journal, err
		}
		if err := move("members", &TenantMember{}, "tenant_id IN ?", tenantIDs); err != nil {
			return counts, journal, err
		}
		if err := move("", &TenantChangeRequest{}, "tenant_id IN ?", tenantIDs); err != nil {
			return counts, journal, err
		}
		if err := move("", &Contract{}, "tenant_id IN ?", tenantIDs); err != nil {
			return counts, journal, err
		}
		if err := move("", &TenantAttachment{}, "tenant_id IN ?", tenantIDs); err != nil {
			return counts, journal, err
		}
	}
	if len(settlementIDs) > 0 {
		if err := move("checkout_settlement_items", &CheckoutSettlementItem{}, "settlement_id IN ?", settlementIDs); err != nil {
			return counts, journal, err
		}
	}
	if len(billIDs) > 0 {
		if err := move("payments", &Payment{}, "bill_id IN ?", billIDs); err != nil {
			return counts, journal, err
		}
		if err := move("bill_payment_requests", &BillPaymentRequest{}, "bill_id IN ?", billIDs); err != nil {
			return counts, journal, err
		}
		if err := move("custom_order_payment_requests", &CustomOrderPaymentRequest{}, "bill_id IN ?", billIDs); err != nil {
			return counts, journal, err
		}
	}
	if len(customMeterIDs) > 0 {
		if err := move("", &CustomMeter{}, "id IN ?", customMeterIDs); err != nil {
			return counts, journal, err
		}
		if err := move("custom_meter_readings", &CustomMeterReading{}, "meter_id IN ?", customMeterIDs); err != nil {
			return counts, journal, err
		}
		if err := move("custom_meter_allocations", &CustomMeterAllocation{}, "meter_id IN ?", customMeterIDs); err != nil {
			return counts, journal, err
		}
		if err := move("custom_meter_shares", &CustomMeterShare{}, "meter_id IN ?", customMeterIDs); err != nil {
			return counts, journal, err
		}
	}
	if len(roomItemIDs) > 0 {
		if err := move("", &RoomItemPhoto{}, "room_item_id IN ?", roomItemIDs); err != nil {
			return counts, journal, err
		}
	}

	renewalWhere := "room_id = ?"
	renewalArgs := []interface{}{room.ID}
	if len(tenantIDs) > 0 {
		renewalWhere += " OR tenant_id IN ?"
		renewalArgs = append(renewalArgs, tenantIDs)
	}
	if err := move("lease_renewals", &LeaseRenewal{}, renewalWhere, renewalArgs...); err != nil {
		return counts, journal, err
	}

	// ---------- 5. 写回文件路径（必须与盘上位置一致） ----------
	for id, rel := range newContractPath {
		if err := tx.Model(&Contract{}).Where("id = ?", id).Update("file_path", rel).Error; err != nil {
			return counts, journal, err
		}
	}
	for id, rel := range newAttachmentPath {
		if err := tx.Model(&TenantAttachment{}).Where("id = ?", id).Update("file_path", rel).Error; err != nil {
			return counts, journal, err
		}
	}
	for id, rel := range newRoomPhotoPath {
		if err := tx.Model(&RoomPhoto{}).Where("id = ?", id).Update("file_path", rel).Error; err != nil {
			return counts, journal, err
		}
	}
	for id, rel := range newMeterPhotoPath {
		if err := tx.Model(&MeterPhoto{}).Where("id = ?", id).Update("file_path", rel).Error; err != nil {
			return counts, journal, err
		}
	}
	for id, rel := range newRoomItemPhotoPath {
		if err := tx.Model(&RoomItemPhoto{}).Where("id = ?", id).Update("file_path", rel).Error; err != nil {
			return counts, journal, err
		}
	}
	for id, rel := range newTenantApplicationPhoto {
		if err := tx.Model(&TenantApplication{}).Where("id = ?", id).Update("id_photo", rel).Error; err != nil {
			return counts, journal, err
		}
	}
	for id, photos := range newRoomApplicationPhotos {
		data, err := json.Marshal(photos)
		if err != nil {
			return counts, journal, err
		}
		if err := tx.Model(&RoomApplication{}).Where("id = ?", id).Update("photos", string(data)).Error; err != nil {
			return counts, journal, err
		}
	}
	for id, photos := range newChangePhotos {
		if err := tx.Model(&TenantChangeRequest{}).Where("id = ?", id).
			Update("new_photos", marshalChangePhotos(photos)).Error; err != nil {
			return counts, journal, err
		}
	}

	return counts, journal, nil
}
