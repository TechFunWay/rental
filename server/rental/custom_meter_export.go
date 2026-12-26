package rental

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"smallgo/server/response"
)

// 自定义表读数导出为 xlsx：自定义表的行由前端按当前筛选、分摊快照与照片数拼好，
// 这里只负责安全校验后按全文本单元格写出 xlsx，避免原先前端拼 CSV 时 WPS/Excel
// 把 2026-12、2026-12-26 自动转成 Dec-26、2026/12/26。
const (
	customMeterExportMaxRows   = 50000
	customMeterExportMaxCols   = 64
	customMeterExportMaxCells  = 500000
	customMeterExportMaxCellSz = 20000
)

type customMeterExportRequest struct {
	MeterName string     `json:"meter_name"`
	Columns   []string   `json:"columns"`
	Rows      [][]string `json:"rows"`
}

// sanitizeExportName 生成安全的文件名片段：去掉路径分隔符、引号与控制字符，限制长度。
func sanitizeExportName(name string) string {
	name = strings.TrimSpace(name)
	var b strings.Builder
	for _, r := range name {
		if r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		if utf8.RuneCountInString(b.String()) >= 60 {
			break
		}
	}
	if strings.TrimSpace(b.String()) == "" {
		return "自定义表"
	}
	return b.String()
}

func handleCustomReadingExport(_ *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req customMeterExportRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.ErrorBadRequest(c, "导出参数格式不正确")
			return
		}
		if len(req.Columns) == 0 || len(req.Columns) > customMeterExportMaxCols {
			response.ErrorBadRequest(c, "导出列数不合法")
			return
		}
		for _, col := range req.Columns {
			if strings.TrimSpace(col) == "" || utf8.RuneCountInString(col) > 100 {
				response.ErrorBadRequest(c, "导出列名不合法")
				return
			}
		}
		if len(req.Rows) > customMeterExportMaxRows || len(req.Rows)*len(req.Columns) > customMeterExportMaxCells {
			response.ErrorBadRequest(c, "导出数据量过大，请缩小账期范围后再导出")
			return
		}
		rows := make([][]string, 0, len(req.Rows)+1)
		rows = append(rows, req.Columns)
		for _, raw := range req.Rows {
			if len(raw) != len(req.Columns) {
				response.ErrorBadRequest(c, "导出行列数与表头不一致")
				return
			}
			row := make([]string, len(raw))
			for i, cell := range raw {
				if utf8.RuneCountInString(cell) > customMeterExportMaxCellSz {
					response.ErrorBadRequest(c, "导出单元格内容过长")
					return
				}
				row[i] = cell
			}
			rows = append(rows, row)
		}
		writeXLSX(c, rentalExportFilename(sanitizeExportName(req.MeterName)+"-读数", "xlsx"), rows)
	}
}
