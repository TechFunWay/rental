// payment_vouchers.go — 收款凭证与「实收金额」口径（2026-12-13 粉丝群需求）。
//
// 需求原话：租客微信转账常把小数点抹掉（应收 508.34 实转 508），造成实收跟账单不一致；
// 希望点收款时能填「实收金额」，统计的地方按实收看。另需上传转账截图当凭证。
//
// 口径（关键，别改错）：
//   - payments.amount 仍是「入账金额」，决定账单已收/欠缴/状态，
//     既有不变式 SUM(payments.amount) = bills.paid_amount 不受任何影响；
//   - payments.actual_amount 是「实际到手金额」，0 表示未单独填写（等同 amount，
//     老数据与老报表数字因此完全不变）；只有统计按实收口径时才参与；
//   - 差额 = amount − actual_amount，正数是抹零/短款，负数是租客多给的零头。
//
// 凭证文件与抄表照片/租户附件同一套存储与校验：
//   <data-dir>/attachments/ledger-<id>/年/月/日/<uuid><ext>，服务端嗅探类型，
//   读取走专属接口做归属校验，越权一律 404，不用公开 /uploads。
// 先上传（挂账单、未绑流水）→ 登记收款时带 voucher_ids 在同一事务里绑定，
// 未绑定的临时凭证由每日任务清理，避免用户选完图又不收款把磁盘堆满。
package rental

import (
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"smallgo/server/audit"
	"smallgo/server/database"
	"smallgo/server/logger"
	"smallgo/server/response"
	"smallgo/server/scheduler"
	"smallgo/server/utils"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// 凭证限制：与抄表照片同档（手机截图够用），单张 20MB、单次 6 张、单条收款 9 张。
const (
	paymentVoucherMaxFileSize = 20 << 20
	paymentVoucherBatchLimit  = 6
	paymentVoucherMaxPerPay   = 9
	// 未绑定凭证的保留时长：超过即回收（用户开了弹窗没点收款、或中途放弃）。
	paymentVoucherUnboundTTL = 24 * time.Hour
)

// 收款方式白名单：也是接口入参校验；空串表示「未记录」，老数据一律为空。
var paymentMethods = map[string]string{
	"":         "未记录",
	"wechat":   "微信转账",
	"alipay":   "支付宝",
	"bank":     "银行转账",
	"cash":     "现金",
	"transfer": "其他转账",
}

// normalizePaymentMethod 兼容中文与拼音写法，落到白名单里的 key；认不出返回错误文案。
func normalizePaymentMethod(v string) (string, string) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "unrecorded", "未记录", "其他":
		if strings.TrimSpace(v) == "其他" {
			return "transfer", ""
		}
		return "", ""
	case "wechat", "weixin", "wx", "微信", "微信转账":
		return "wechat", ""
	case "alipay", "支付宝":
		return "alipay", ""
	case "bank", "银行", "银行转账":
		return "bank", ""
	case "cash", "现金":
		return "cash", ""
	case "transfer", "其他转账":
		return "transfer", ""
	}
	return "", "收款方式只能是微信转账 / 支付宝 / 银行转账 / 现金 / 其他转账"
}

// paymentActualOf 取一条收款的实际到手金额：未单独填写（0 或负）时等同入账金额。
// 老数据因此天然计入实收口径，不需要回填。
func paymentActualOf(amount, actual float64) float64 {
	if actual > 0 {
		return round2(actual)
	}
	return round2(amount)
}

// paymentAmountExpr 给统计 SQL 用的金额表达式：basis=actual 时按实收，否则按入账。
// 用 CASE 而不是新列，是为了让「未填实收」的老流水自动回落到入账金额。
func paymentAmountExpr(basis string) string {
	if basis == paymentStatActual {
		return "CASE WHEN actual_amount > 0 THEN actual_amount ELSE amount END"
	}
	return "amount"
}

// PaymentVoucher 收款凭证（转账截图/回单照片）。PaymentID=0 表示已上传但还没绑定流水。
type PaymentVoucher struct {
	ID        uint      `gorm:"primarykey" json:"id"`
	UserID    uint      `gorm:"index" json:"-"`                                          // 上传人，仅溯源
	LedgerID  uint      `gorm:"column:org_id;index;not null;default:0" json:"ledger_id"` // 归属台账
	BillID    uint      `gorm:"index;not null" json:"bill_id"`
	PaymentID uint      `gorm:"index;not null;default:0" json:"payment_id"`              // 0=未绑定收款流水
	FileName  string    `gorm:"not null" json:"file_name"`
	FilePath  string    `json:"-"`
	FileSize  int64     `json:"file_size"`
	MimeType  string    `json:"mime_type"`
	CreatedAt time.Time `json:"created_at"`
}

func (PaymentVoucher) TableName() string { return "payment_vouchers" }

func init() {
	database.RegisterModels(&PaymentVoucher{})

	// 未绑定的凭证每天回收一次（文件走既有清理待办，保证数据库回滚时不碰磁盘）。
	scheduler.Register(scheduler.Job{
		Name:       "rental-payment-voucher-cleanup",
		Daily:      "03:20",
		RunAtStart: false,
		Run: func() {
			if appDB != nil {
				cleanupUnboundPaymentVouchers(appDB, time.Now())
			}
		},
	})
}

// cleanupUnboundPaymentVouchers 删除超过 TTL 仍未绑定流水的凭证（先登记清理待办再删行）。
// 返回处理条数，便于测试与日志观察。
func cleanupUnboundPaymentVouchers(db *gorm.DB, now time.Time) int {
	var stale []PaymentVoucher
	if err := db.Where("payment_id = 0 AND created_at < ?", now.Add(-paymentVoucherUnboundTTL)).
		Find(&stale).Error; err != nil {
		logger.Warn("收款凭证清理查询失败: %v", err)
		return 0
	}
	if len(stale) == 0 {
		return 0
	}
	ids := make([]uint, 0, len(stale))
	for _, v := range stale {
		ids = append(ids, v.ID)
	}
	err := withImmediateTx(db, func(tx *gorm.DB) error {
		jobs := make([]FileCleanupOutbox, 0, len(stale))
		for _, v := range stale {
			if strings.TrimSpace(v.FilePath) != "" {
				jobs = append(jobs, FileCleanupOutbox{Kind: fileCleanupAttachment, LedgerID: v.LedgerID, RelativePath: v.FilePath})
			}
		}
		if err := enqueueFileCleanups(tx, jobs); err != nil {
			return err
		}
		return tx.Where("id IN ? AND payment_id = 0", ids).Delete(&PaymentVoucher{}).Error
	})
	if err != nil {
		logger.Warn("收款凭证清理失败 count=%d: %v", len(stale), err)
		return 0
	}
	flushFileCleanupOutbox(db)
	logger.Info("已回收未绑定收款凭证 %d 个", len(stale))
	return len(stale)
}

// voucherImageTypes 凭证允许的内容类型：只收图片（转账截图/回单照片），
// 与抄表照片同口径；PDF 走租户附件，不在这里放开。
var voucherImageTypes = map[string]string{
	"image/jpeg": ".jpg",
	"image/png":  ".png",
	"image/gif":  ".gif",
	"image/webp": ".webp",
	"image/heic": ".heic",
	"image/heif": ".heif",
}

// setupPaymentVoucherRoutes 挂收款凭证接口。
// 权限：凭证是收款动作的一部分，与收款同档（账单模块 edit 可传可删、view 可看）。
func setupPaymentVoucherRoutes(api *gin.RouterGroup, db *gorm.DB) {
	view := requireLedgerModule(db, ModuleBills, PermView)
	edit := requireLedgerModule(db, ModuleBills, PermEdit)
	api.POST("/rental/bills/:id/payment-vouchers", edit, handlePaymentVoucherUpload(db))
	api.GET("/rental/payment-vouchers", view, handlePaymentVoucherList(db))
	api.GET("/rental/payment-vouchers/:id/file", view, handlePaymentVoucherFile(db))
	api.DELETE("/rental/payment-vouchers/:id", edit, handlePaymentVoucherDelete(db))
}

// savePaymentVoucherFiles 落盘并建记录（内容嗅探定扩展名，绝不信任客户端文件名）。
// 返回成功保存的行；单个文件失败即整体报错（收款弹窗里用户要看到确切原因）。
func savePaymentVoucherFiles(db *gorm.DB, c *gin.Context, files []*multipart.FileHeader, bill *Bill, label string) ([]PaymentVoucher, error) {
	var existing int64
	if err := db.Model(&PaymentVoucher{}).Where("bill_id = ? AND org_id = ?", bill.ID, bill.LedgerID).Count(&existing).Error; err != nil {
		return nil, fmt.Errorf("查询已有凭证失败")
	}
	if int(existing)+len(files) > paymentVoucherMaxPerPay {
		return nil, fmt.Errorf("同一账单最多存 %d 张收款凭证", paymentVoucherMaxPerPay)
	}
	created := make([]PaymentVoucher, 0, len(files))
	for _, fh := range files {
		if fh.Size <= 0 || fh.Size > paymentVoucherMaxFileSize {
			return created, fmt.Errorf("%s：文件为空或超过 20MB", fh.Filename)
		}
		src, err := fh.Open()
		if err != nil {
			return created, fmt.Errorf("%s：读取上传文件失败", fh.Filename)
		}
		header := make([]byte, 512)
		n, readErr := src.Read(header)
		src.Close()
		if n == 0 || (readErr != nil && n < 512 && readErr.Error() != "EOF") {
			if n == 0 {
				return created, fmt.Errorf("%s：读取文件内容失败", fh.Filename)
			}
		}
		mimeType := http.DetectContentType(header[:n])
		ext, allowed := voucherImageTypes[mimeType]
		if !allowed {
			return created, fmt.Errorf("%s：收款凭证只支持图片（转账截图/回单照片）", fh.Filename)
		}
		now := time.Now()
		rel := attachmentLedgerRel(bill.LedgerID, now, uuid.New().String()+ext)
		abs := attachmentAbsPath(rel)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return created, fmt.Errorf("创建存储目录失败")
		}
		if err := c.SaveUploadedFile(fh, abs); err != nil {
			return created, fmt.Errorf("保存凭证失败")
		}
		row := PaymentVoucher{
			UserID: currentUserID(c), LedgerID: bill.LedgerID, BillID: bill.ID,
			FileName: strings.TrimSpace(fh.Filename), FilePath: rel, FileSize: fh.Size, MimeType: mimeType,
		}
		if row.FileName == "" {
			row.FileName = strings.TrimSpace(label) + ext
		}
		if err := db.Create(&row).Error; err != nil {
			_ = os.Remove(abs)
			return created, fmt.Errorf("保存凭证记录失败")
		}
		created = append(created, row)
	}
	return created, nil
}

// handlePaymentVoucherUpload 上传收款凭证（multipart：files/file）。
// 此时还没有流水 id，先挂账单、payment_id=0；登记收款成功后再绑定。
func handlePaymentVoucherUpload(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		bill, ok := findUserBill(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, bill.LedgerID, ModuleBills, PermEdit) {
			return
		}
		form, err := c.MultipartForm()
		if err != nil {
			response.ErrorBadRequest(c, "请选择要上传的转账截图")
			return
		}
		files := append(form.File["files"], form.File["file"]...)
		if len(files) == 0 {
			response.ErrorBadRequest(c, "请选择要上传的转账截图")
			return
		}
		if len(files) > paymentVoucherBatchLimit {
			response.ErrorBadRequest(c, fmt.Sprintf("单次最多上传 %d 张凭证", paymentVoucherBatchLimit))
			return
		}
		created, saveErr := savePaymentVoucherFiles(db, c, files, bill, "收款凭证")
		if saveErr != nil {
			// 已经落盘的部分要回滚，避免留下半批孤儿文件。
			for _, v := range created {
				_ = os.Remove(attachmentAbsPath(v.FilePath))
				_ = db.Delete(&v).Error
			}
			response.ErrorBadRequest(c, saveErr.Error())
			return
		}
		response.Success(c, gin.H{"uploaded": len(created), "items": created})
	}
}

// handlePaymentVoucherList 按账单或流水列凭证（收款记录页展开看凭证、账单详情用）。
func handlePaymentVoucherList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, empty := scopeLedger(db.Model(&PaymentVoucher{}), c)
		if empty {
			response.Success(c, []PaymentVoucher{})
			return
		}
		if id := utils.Atoi(c.Query("bill_id"), 0); id > 0 {
			query = query.Where("bill_id = ?", id)
		}
		if id := utils.Atoi(c.Query("payment_id"), 0); id > 0 {
			query = query.Where("payment_id = ?", id)
		} else if strings.TrimSpace(c.Query("payment_id")) == "0" {
			query = query.Where("payment_id = 0")
		}
		if id := utils.Atoi(c.Query("room_id"), 0); id > 0 {
			query = query.Where("bill_id IN (?)", db.Model(&Bill{}).Select("id").Where("room_id = ?", id))
		}
		items := make([]PaymentVoucher, 0)
		if err := query.Order("id ASC").Limit(200).Find(&items).Error; err != nil {
			response.ErrorInternal(c, "查询收款凭证失败")
			return
		}
		response.Success(c, items)
	}
}

// findUserVoucher 取一条本次请求可见台账内的凭证；不可见与不存在同样回 404，
// 不给用 ID 探测别的台账留机会（与抄表照片同口径）。
func findUserVoucher(db *gorm.DB, c *gin.Context) (PaymentVoucher, bool) {
	id := utils.Atoi(c.Param("id"), 0)
	if id <= 0 {
		response.ErrorBadRequest(c, "凭证不存在")
		return PaymentVoucher{}, false
	}
	var voucher PaymentVoucher
	if err := db.First(&voucher, id).Error; err != nil {
		response.ErrorNotFound(c, "凭证不存在")
		return PaymentVoucher{}, false
	}
	if !inLedgerScope(c, voucher.LedgerID) {
		response.ErrorNotFound(c, "凭证不存在")
		return PaymentVoucher{}, false
	}
	return voucher, true
}

// handlePaymentVoucherFile 流式返回凭证（inline 预览；download=1 时按原文件名下载）。
func handlePaymentVoucherFile(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		voucher, ok := findUserVoucher(db, c)
		if !ok {
			return
		}
		abs, found := attachmentResolve(voucher.LedgerID, voucher.FilePath)
		if !found || !fileExists(abs) {
			response.ErrorNotFound(c, "凭证文件不存在")
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Disposition", contractDisposition(c, voucher.FileName, c.Query("download") == "1"))
		if voucher.MimeType != "" {
			c.Header("Content-Type", voucher.MimeType)
		}
		c.File(abs)
	}
}

// handlePaymentVoucherDelete 删除一张凭证（上传错了重传）。
// 已绑定流水的凭证也允许删：收款本身不改，只去掉附件；操作进审计。
func handlePaymentVoucherDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		voucher, ok := findUserVoucher(db, c)
		if !ok {
			return
		}
		if !requireLedgerWrite(db, c, voucher.LedgerID, ModuleBills, PermEdit) {
			return
		}
		err := withImmediateTx(db, func(tx *gorm.DB) error {
			if err := enqueueFileCleanups(tx, fileCleanupJobs(fileCleanupAttachment, voucher.LedgerID, []string{voucher.FilePath})); err != nil {
				return err
			}
			res := tx.Where("id = ?", voucher.ID).Delete(&PaymentVoucher{})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return errDeleteTargetChanged
			}
			return nil
		})
		if err != nil {
			handleDeleteTransactionError(c, "凭证不存在", "删除收款凭证失败", err)
			return
		}
		flushFileCleanupOutbox(db)
		audit.Log(db, c, "rental.payment.voucher.delete", "payment", voucher.LedgerID,
			fmt.Sprintf("账单 %d 凭证 %d %s", voucher.BillID, voucher.ID, voucher.FileName))
		response.Success(c, gin.H{"id": voucher.ID})
	}
}

// bindPaymentVouchersTx 把收款弹窗里先上传的凭证绑到这条流水上。
//
// 只接受「同台账 + 同账单 + 尚未绑定 + 同一上传人」的凭证，数量必须一一对上；
// 任何一条不满足就整笔收款失败回滚，绝不允许把别人的或上次没用完的凭证挂过来。
func bindPaymentVouchersTx(tx *gorm.DB, c *gin.Context, bill *Bill, payment *Payment, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	unique := make([]uint, 0, len(ids))
	seen := map[uint]bool{}
	for _, id := range ids {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return nil
	}
	if len(unique) > paymentVoucherMaxPerPay {
		return newBillWriteError("收款凭证最多只能绑定 %d 张", paymentVoucherMaxPerPay)
	}
	var rows []PaymentVoucher
	if err := tx.Where("id IN ? AND org_id = ? AND bill_id = ? AND payment_id = 0 AND user_id = ?",
		unique, bill.LedgerID, bill.ID, currentUserID(c)).Find(&rows).Error; err != nil {
		logger.Warn("绑定收款凭证查询失败 bill=%d: %v", bill.ID, err)
		return newBillWriteError("绑定收款凭证失败，请重试")
	}
	if len(rows) != len(unique) {
		return newBillWriteError("部分收款凭证已失效或不属于本账单，请重新上传后再提交")
	}
	if err := tx.Model(&PaymentVoucher{}).Where("id IN ? AND payment_id = 0", unique).Update("payment_id", payment.ID).Error; err != nil {
		return newBillWriteError("绑定收款凭证失败，请重试")
	}
	return nil
}
// paymentVoucherCounts 一次查回多条收款各自的凭证张数（列表页避免 N+1 查询）。
func paymentVoucherCounts(db *gorm.DB, paymentIDs []uint) map[uint]int {
	out := make(map[uint]int, len(paymentIDs))
	if len(paymentIDs) == 0 {
		return out
	}
	type countRow struct {
		PaymentID uint
		Total     int
	}
	rows := make([]countRow, 0, len(paymentIDs))
	if err := db.Model(&PaymentVoucher{}).Select("payment_id, COUNT(*) as total").
		Where("payment_id IN ?", paymentIDs).Group("payment_id").Scan(&rows).Error; err != nil {
		logger.Warn("统计收款凭证张数失败: %v", err)
		return out
	}
	for _, r := range rows {
		out[r.PaymentID] = r.Total
	}
	return out
}