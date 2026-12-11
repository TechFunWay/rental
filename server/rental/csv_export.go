// csv_export.go — CSV 导出的公式注入防护。
//
// 为什么需要：电子表格（Excel / WPS / Numbers）会把以 = + - @ 开头的单元格
// 当成公式执行，租户姓名、备注、房号这些用户录入内容原样写进 CSV 就构成
// CSV 公式注入——打开导出文件时可能触发 =HYPERLINK(...) 一类外链请求，
// 派出所等场景还会把文件转交第三方打开。
//
// 为什么做成包装函数而不是在每处 WriteCSV 前手工转义：本仓库有 10 处导出
// （导入模板、账单、房源、租户各两个分支），逐个改必然漏；包装函数把
// 「安全」变成默认路径，新增导出只要调 writeCSV 就自带防护。
//
// 与 collect 的实现口径一致（collect/server/collect/export.go 的 csvCell），
// 家族统一做法：命中危险首字符时前置一个单引号，电子表格会按文本处理，
// 多出的引号在单元格里不可见。
package rental

import (
	"unicode"

	"github.com/gin-gonic/gin"

	"smallgo/server/utils"
)

// csvCell 公式注入防护：电子表格会把 = + - @、Tab、CR/LF 等危险前缀
// 当公式执行；前导空白或控制字符也不能用来绕过检查。命中时给整个原始
// 单元格前置一个单引号，普通文本保持原样。
func csvCell(s string) string {
	if s == "" {
		return s
	}
	for _, r := range s {
		// 控制字符（含 Tab/CR/LF）与不可见格式字符本身就是危险前缀；
		// 即使后面不是公式也按文本保护，避免不同表格软件解释不一致。
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "'" + s
		}
		if unicode.IsSpace(r) {
			continue
		}
		switch r {
		case '=', '+', '-', '@':
			return "'" + s
		default:
			return s
		}
	}
	return s
}

// writeCSV 先做公式注入防护再交给框架的 WriteCSV（负责 BOM 与下载头）。
func writeCSV(c *gin.Context, filename string, rows [][]string) {
	safe := make([][]string, len(rows))
	for i, row := range rows {
		cells := make([]string, len(row))
		for j, cell := range row {
			cells[j] = csvCell(cell)
		}
		safe[i] = cells
	}
	utils.WriteCSV(c, filename, safe)
}
