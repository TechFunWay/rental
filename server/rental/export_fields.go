package rental

import (
	"fmt"
	"strings"
	"time"

	"smallgo/server/response"

	"github.com/gin-gonic/gin"
)

// exportFieldOption 导出字段选择器的一项：Label 与导出表头逐字一致（也用作
// fields 查询参数的取值），Required 表示「要保留导回原件能力时不能去掉这一列」。
type exportFieldOption struct {
	Label    string `json:"label"`
	Required bool   `json:"required,omitempty"`
}

// exportKindFields 各导出的完整表头来源。顺序即导出表头顺序，新增列自动出现在
// 选择器里，不需要再维护一份重复清单。
func exportKindFields(kind string) ([]string, []string, bool) {
	switch kind {
	case "bills":
		return billExportColumns, []string{"房号"}, true
	case "rooms":
		return roomExportColumns[:], []string{"房号"}, true
	case "tenants":
		return tenantColumns[:], []string{"房号", "姓名"}, true
	case "meters":
		// 账期/抄表时间/房号是抄表记录原样回导的最小定位与时间信息；
		// 只勾部分列做统计时仍允许导出，前端会提示缺少回导必需列。
		return meterExportColumns[:], []string{"账期", "抄表时间", "房号"}, true
	case "payments":
		return paymentExportHeader, nil, true
	case "custom-meters":
		return customMeterExportFieldLabels, nil, true
	}
	return nil, nil, false
}

// customMeterExportFieldLabels 自定义表抄表导出的表头。该导出目前在前端本地拼
// CSV（CustomMetersView doExport），这里只提供与它逐字一致的可选字段清单。
var customMeterExportFieldLabels = []string{
	"账期", "本期读数", "上期读数", "用量", "单价", "本期金额", "抄表时间", "备注",
	"分摊方式", "分摊人数", "分摊明细", "照片数", "创建时间", "更新时间",
}

func exportFieldOptions(kind string) ([]exportFieldOption, bool) {
	headers, required, ok := exportKindFields(kind)
	if !ok {
		return nil, false
	}
	req := make(map[string]bool, len(required))
	for _, label := range required {
		req[label] = true
	}
	out := make([]exportFieldOption, 0, len(headers))
	for _, label := range headers {
		out = append(out, exportFieldOption{Label: label, Required: req[label]})
	}
	return out, true
}

// exportFieldsHandler 返回某类导出的可选字段清单，供前端勾选。
// 权限由路由上的 requireModule 控制，与对应导出的查看档一致。
func exportFieldsHandler(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		fields, ok := exportFieldOptions(kind)
		if !ok {
			response.ErrorBadRequest(c, "不支持的导出类型")
			return
		}
		response.Success(c, gin.H{"kind": kind, "fields": fields})
	}
}

// selectExportColumns 按 ?fields=列名1,列名2 选出要导出的列。
// 不传 fields 时保持原样（全部列，旧调用方和回导模板兼容）；传了则：
//   - 只保留勾选列，并维持导出表头的原始顺序（不按参数顺序重排）；
//   - 未知名直接 400，避免拼错后静默少列；
//   - 重复列去重；空列表 400。
//
// fields 支持逗号分隔及重复参数（两种都兼容）。
func selectExportColumns(c *gin.Context, rows [][]string) ([][]string, error) {
	if len(rows) == 0 {
		return rows, nil
	}
	raw := c.QueryArray("fields")
	if len(raw) == 0 {
		return rows, nil
	}
	requested := make([]string, 0, len(raw))
	seenReq := map[string]bool{}
	hasToken := false
	for _, chunk := range raw {
		for _, part := range strings.Split(chunk, ",") {
			label := strings.TrimSpace(part)
			if label == "" {
				continue
			}
			hasToken = true
			if !seenReq[label] {
				seenReq[label] = true
				requested = append(requested, label)
			}
		}
	}
	if !hasToken {
		return rows, nil
	}
	headers := rows[0]
	index := make(map[string]int, len(headers))
	for i, h := range headers {
		if _, dup := index[h]; !dup {
			index[h] = i
		}
	}
	for _, label := range requested {
		if _, ok := index[label]; !ok {
			return nil, fmt.Errorf("不支持的导出字段：%s", label)
		}
	}
	picked := make([]int, 0, len(headers))
	for i, h := range headers {
		if seenReq[h] {
			picked = append(picked, i)
		}
	}
	if len(picked) == 0 {
		return nil, fmt.Errorf("请至少选择一个导出字段")
	}
	out := make([][]string, len(rows))
	for r, row := range rows {
		next := make([]string, len(picked))
		for j, idx := range picked {
			if idx < len(row) {
				next[j] = row[idx]
			}
		}
		out[r] = next
	}
	return out, nil
}

// rentalExportFilename 统一导出文件名：日期时间按 YYYY-MM-DD_HH-mm-ss 拼接。
// 说明：文件名不能含冒号（Windows 不允许），所以时间部分用连字符代替冒号，
// 日期主体与界面统一为 YYYY-MM-DD；备份/导出存档名的历史格式不动。
func rentalExportFilename(label, ext string) string {
	return label + "_" + time.Now().Format("2006-01-02_15-04-05") + "." + ext
}

// writeExportRows 统一处理「字段选择 + 输出 CSV/XLSX」。
// label 是导出文件名前缀（如「租房管理-账单」），format=xlsx 时写 xlsx，否则 CSV。
func writeExportRows(c *gin.Context, rows [][]string, label, format string) {
	selected, err := selectExportColumns(c, rows)
	if err != nil {
		response.ErrorBadRequest(c, err.Error())
		return
	}
	if strings.EqualFold(format, "xlsx") {
		writeXLSX(c, rentalExportFilename(label, "xlsx"), selected)
		return
	}
	writeCSV(c, rentalExportFilename(label, "csv"), selected)
}
