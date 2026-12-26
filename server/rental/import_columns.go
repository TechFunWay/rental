package rental

import (
	"fmt"
	"strings"
)

// 导入列映射：按表头名定位列，不再要求列顺序与模板一致（2026-12-11 用户要求）。
//
// 设计要点：
//   - 先读表头行，建立「列名 -> 列序号」；数据行按表头找到的序号取值；
//   - 列顺序随意：姓名可以在第 1 列也可以在第 3 列；
//   - 多出的列（如导出带的「应收/已收/状态」）直接忽略，不报错；
//   - 缺少必需列才报错，并把缺哪些、表头实际有什么都列出来；
//   - 支持常见别名（租户姓名/手机/身份证等），兼容手工整理的表。

// columnAliases 表头别名：键是模板列名，值是可接受的常见写法。
var columnAliases = map[string][]string{
	"小区":     {"小区", "小区名称", "项目", "楼盘", "区域", "社区"},
	"房号":     {"房号", "房间号", "房间", "门牌号", "房源", "房源名称"},
	"姓名":     {"姓名", "租户名", "租户姓名", "租客姓名", "租户", "租客"},
	"电话":     {"电话", "手机", "手机号", "手机号码", "联系电话", "联系方式"},
	"身份证号":   {"身份证号", "身份证", "身份证号码", "证件号"},
	"入住日期":   {"入住日期", "入住时间", "起租日期", "开始日期"},
	"租约到期日":  {"租约到期日", "到期日", "租约到期", "合同到期日", "截止日期", "到期时间"},
	"押金":     {"押金", "押金金额", "押金(元)"},
	"月份":     {"月份", "账期", "期间", "所属月份"},
	"水费模式":   {"水费模式", "水费计费方式"},
	"水费单价":   {"水费单价", "水价"},
	"水费包月金额": {"水费包月金额", "水费包月", "包月水费"},
	"缴费周期":   {"缴费周期", "付款周期", "交费周期"},
	"缴费日":    {"缴费日", "缴费日期", "交费日", "出账日"},
	"提前提醒天数": {"提前提醒天数", "提前提醒", "提醒天数"},
	"备注":     {"备注", "说明", "抄表备注"},
	"楼栋":     {"楼栋", "栋", "楼号", "栋号"},
	"单元":     {"单元", "单元号"},
	"楼层":     {"楼层", "层"},
	"默认租金":   {"默认租金", "租金", "月租", "月租金"},
	"默认卫生费":  {"默认卫生费", "卫生费"},
	"默认管理费":  {"默认管理费", "管理费"},
	"电费单价":   {"电费单价", "电价"},
	"燃气单价":   {"燃气单价", "气价", "燃气费单价"},
	"水表底数":   {"水表底数", "水表初始读数", "初始水表"},
	"电表底数":   {"电表底数", "电表初始读数", "初始电表"},
	"燃气表底数":  {"燃气表底数", "燃气初始读数", "初始燃气表", "气表底数"},
	"定位地址":   {"定位地址", "地址", "位置"},
	"面积(㎡)":  {"面积(㎡)", "面积", "面积(m2)", "面积(平米)"},
	"房源类型":   {"房源类型", "房源形态", "类型", "房型"},
	"房源ID":   {"房源ID", "房源id", "房间ID", "room_id"},
	"租户":     {"租户", "租户名", "姓名", "租客"},
	"账期":     {"账期", "月份", "期间", "抄表账期", "所属账期", "抄表月份"},
	"水表读数":   {"水表读数", "水表", "本月水表", "本期水表", "水表本月读数", "水表本期读数", "水表本次读数", "当前水表读数", "水表当前读数", "水表数"},
	"电表读数":   {"电表读数", "电表", "本月电表", "本期电表", "电表本月读数", "电表本期读数", "电表本次读数", "当前电表读数", "电表当前读数", "电表数"},
	"燃气表读数":  {"燃气表读数", "燃气表", "燃气读数", "燃气", "气表读数", "本月燃气表", "本期燃气表", "燃气表本月读数", "燃气表本期读数", "燃气表本次读数", "当前燃气表读数", "燃气表当前读数", "燃气表数"},
	"上月水表":   {"上月水表", "上期水表", "水表上次读数"},
	"本月水表":   {"本月水表", "本期水表", "水表本次读数"},
	"上月电表":   {"上月电表", "上期电表", "电表上次读数"},
	"本月电表":   {"本月电表", "本期电表", "电表本次读数"},
	"上月燃气表":  {"上月燃气表", "上期燃气表", "燃气上次读数"},
	"本月燃气表":  {"本月燃气表", "本期燃气表", "燃气本次读数"},
	"水费实际金额": {"水费实际金额", "水费金额", "实收水费"},
	"电费实际金额": {"电费实际金额", "电费金额", "实收电费"},
	"燃气实际金额": {"燃气实际金额", "燃气费金额", "实收燃气费"},
	"抄表时间":   {"抄表时间", "抄表日期", "读表时间", "读数时间", "抄表日", "上门日期"},
}

// normalizeHeaderCell 表头归一化：去 BOM、去空格、全角括号统一、转小写。
func normalizeHeaderCell(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "\ufeff")
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "\u3000", "")
	s = strings.ReplaceAll(s, "（", "(")
	s = strings.ReplaceAll(s, "）", ")")
	return strings.ToLower(s)
}

// buildColumnIndexFor 从表头构建 模板列名 -> 列序号。
// 以模板列名为权威：某一格只要与模板某列的列名或别名一致，就归到那一列。
// 这样同一别名（如「租户名」）在账单模板里对应「租户名」列、在租客模板里对应「姓名」列。
func buildColumnIndexFor(header []string, template []string) map[string]int {
	idx := make(map[string]int, len(template))
	for i, cell := range header {
		key := normalizeHeaderCell(cell)
		if key == "" {
			continue
		}
		for _, col := range template {
			if _, exists := idx[col]; exists {
				continue
			}
			if headerMatchesColumn(key, col) {
				idx[col] = i
				break
			}
		}
	}
	return idx
}

// headerMatchesColumn 判断归一化后的表头格是否属于模板列 col。
func headerMatchesColumn(normCell, col string) bool {
	if normalizeHeaderCell(col) == normCell {
		return true
	}
	for _, a := range columnAliases[col] {
		if normalizeHeaderCell(a) == normCell {
			return true
		}
	}
	return false
}

// reorderRecord 按模板列顺序重排一行；表头里没有的列填空，多出的列丢弃。
func reorderRecord(rec []string, idx map[string]int, template []string) []string {
	out := make([]string, len(template))
	for i, col := range template {
		if j, ok := idx[col]; ok && j < len(rec) {
			// 原样拷贝，不 TrimSpace：错误提示里要能看到用户填的原值（含尾随空格）。
			out[i] = rec[j]
		}
	}
	return out
}

// missingRequiredColumns 返回缺失的必需列。
func missingRequiredColumns(idx map[string]int, required []string) []string {
	var missing []string
	for _, col := range required {
		if _, ok := idx[col]; !ok {
			missing = append(missing, col)
		}
	}
	return missing
}

// headerSummary 给报错用：把实际表头拼成一句话。
func headerSummary(header []string) string {
	parts := make([]string, 0, len(header))
	for _, h := range header {
		h = strings.TrimSpace(h)
		if h != "" {
			parts = append(parts, h)
		}
	}
	if len(parts) == 0 {
		return "（表头为空）"
	}
	return strings.Join(parts, "、")
}

// mapImportRecords 把上传记录按表头重排成模板顺序，返回重排后的记录（首行是模板表头）。
// 这是「按表头识别列」的唯一入口，CSV 与 XLSX 共用。
func mapImportRecords(records [][]string, template []string, required []string) ([][]string, error) {
	if len(records) < 1 {
		return nil, errCSV("文件为空，请使用系统提供的模板")
	}
	idx := buildColumnIndexFor(records[0], template)
	if missing := missingRequiredColumns(idx, required); len(missing) > 0 {
		return nil, errCSV(fmt.Sprintf("表头缺少必需列：%s。请确认第一行是表头；当前表头为：%s",
			strings.Join(missing, "、"), headerSummary(records[0])))
	}
	out := make([][]string, 0, len(records))
	out = append(out, append([]string(nil), template...))
	for _, rec := range records[1:] {
		out = append(out, reorderRecord(rec, idx, template))
	}
	return out, nil
}
