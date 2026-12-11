package rental

import "strings"

// buildListOrder 只允许白名单字段参与排序，direction 也只认 asc/desc。
// 默认排序原样返回，保证老客户端和不带排序参数的调用行为不变。
func buildListOrder(allowed map[string]string, defaultOrder, tieBreaker, sortKey, order string) string {
	sortKey = strings.TrimSpace(sortKey)
	expression, ok := allowed[sortKey]
	if !ok {
		return defaultOrder
	}

	direction := "ASC"
	if strings.EqualFold(strings.TrimSpace(order), "desc") {
		direction = "DESC"
	}
	return expression + " " + direction + ", " + tieBreaker
}
