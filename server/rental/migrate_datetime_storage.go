package rental

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"smallgo/server/database"

	"gorm.io/gorm"
)

// 历史数据库里的 datetime 列原来是 go-sqlite3 默认格式
// `2006-01-02 15:04:05.999999999-07:00`（带小数秒和时区后缀）。
// 新写入口径由 database 的 SQLite 驱动包装层统一为本地墙钟
// `YYYY-MM-DD HH:mm:ss`，这条升级负责把老库全部 datetime 列幂等改成同一格式：
//   - 带时区的旧值先换算到服务器本地时间，再截到秒；
//   - 已经是标准格式的值原样不动（重复执行安全）；
//   - 无法识别的值直接报错回滚，不猜、不清空，避免升级后读到错的时间。
func init() {
	database.Upgrades = append(database.Upgrades, database.Upgrade{
		Version: "0.16.0",
		Name:    "rental_datetime_storage_normalize",
		Upgrade: normalizeDateTimeStorage,
	})
}

func normalizeDateTimeStorage(db *gorm.DB) error {
	var tables []string
	if err := db.Raw("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name").Scan(&tables).Error; err != nil {
		return fmt.Errorf("读取数据表清单失败: %w", err)
	}
	for _, table := range tables {
		columns, err := datetimeStorageColumns(db, table)
		if err != nil {
			return err
		}
		for _, column := range columns {
			if err := normalizeDateTimeStorageColumn(db, table, column); err != nil {
				return err
			}
		}
	}
	return nil
}

func datetimeStorageColumns(db *gorm.DB, table string) ([]string, error) {
	rows, err := db.Raw("PRAGMA table_info(" + quoteSQLiteIdent(table) + ")").Rows()
	if err != nil {
		return nil, fmt.Errorf("读取数据表 %s 结构失败: %w", table, err)
	}
	defer rows.Close()
	columns := make([]string, 0, 4)
	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultV   sql.NullString
			primaryKey int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultV, &primaryKey); err != nil {
			return nil, fmt.Errorf("读取数据表 %s 列信息失败: %w", table, err)
		}
		lowerType := strings.ToLower(strings.TrimSpace(colType))
		if strings.Contains(lowerType, "datetime") || strings.Contains(lowerType, "timestamp") {
			columns = append(columns, name)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历数据表 %s 列信息失败: %w", table, err)
	}
	return columns, nil
}

type datetimeStorageUpdate struct {
	rowID      int64
	normalized string
}

func normalizeDateTimeStorageColumn(db *gorm.DB, table, column string) error {
	tableIdent := quoteSQLiteIdent(table)
	columnIdent := quoteSQLiteIdent(column)
	query := fmt.Sprintf(
		"SELECT rowid, CAST(%s AS TEXT) FROM %s WHERE %s IS NOT NULL AND CAST(%s AS TEXT) <> '' ORDER BY rowid",
		columnIdent, tableIdent, columnIdent, columnIdent,
	)
	rows, err := db.Raw(query).Rows()
	if err != nil {
		return fmt.Errorf("读取 %s.%s 历史时间失败: %w", table, column, err)
	}
	updates := make([]datetimeStorageUpdate, 0)
	for rows.Next() {
		var (
			rowID int64
			raw   string
		)
		if err := rows.Scan(&rowID, &raw); err != nil {
			rows.Close()
			return fmt.Errorf("读取 %s.%s 第 %d 行历史时间失败: %w", table, column, rowID, err)
		}
		normalized, changed, err := normalizeSQLiteDateTimeText(raw)
		if err != nil {
			rows.Close()
			return fmt.Errorf("%s.%s 第 %d 行: %w", table, column, rowID, err)
		}
		if changed {
			updates = append(updates, datetimeStorageUpdate{rowID: rowID, normalized: normalized})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("遍历 %s.%s 历史时间失败: %w", table, column, err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("关闭 %s.%s 历史时间结果集失败: %w", table, column, err)
	}
	for _, update := range updates {
		if err := db.Exec("UPDATE "+tableIdent+" SET "+columnIdent+" = ? WHERE rowid = ?", update.normalized, update.rowID).Error; err != nil {
			return fmt.Errorf("更新 %s.%s 第 %d 行历史时间失败: %w", table, column, update.rowID, err)
		}
	}
	return nil
}

var sqliteDateTimeOffsetLayouts = []string{
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05-07:00",
	"2006-01-02T15:04:05.999999999-07:00",
	"2006-01-02T15:04:05-07:00",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05Z07:00",
	"2006-01-02T15:04:05.999999999Z07:00",
	"2006-01-02T15:04:05Z07:00",
}

var sqliteDateTimeNaiveLayouts = []string{
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04",
	"2006-01-02T15:04",
	"2006-01-02",
}

// normalizeSQLiteDateTimeText 把一行历史 datetime 文本归一成标准本地墙钟格式。
// 返回值 changed 为 false 表示原值已是标准格式，不需要更新。
func normalizeSQLiteDateTimeText(raw string) (normalized string, changed bool, err error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return raw, false, nil
	}
	if len(value) == len(sqliteWallClockLayout) {
		if _, parseErr := time.ParseInLocation("2006-01-02 15:04:05", value, time.Local); parseErr == nil {
			return value, false, nil
		}
	}
	for _, layout := range sqliteDateTimeOffsetLayouts {
		if t, parseErr := time.Parse(layout, value); parseErr == nil {
			out := formatNormalizedSQLiteDateTime(t)
			return out, out != raw, nil
		}
	}
	for _, layout := range sqliteDateTimeNaiveLayouts {
		if t, parseErr := time.ParseInLocation(layout, value, time.Local); parseErr == nil {
			out := formatNormalizedSQLiteDateTime(t)
			return out, out != raw, nil
		}
	}
	return "", false, fmt.Errorf("无法识别的日期时间格式 %q", raw)
}

const sqliteWallClockLayout = "2006-01-02 15:04:05"

func formatNormalizedSQLiteDateTime(t time.Time) string {
	if t.IsZero() || (t.Year() == 1 && t.Month() == time.January && t.Day() == 1 &&
		t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0) {
		return "0001-01-01 00:00:00"
	}
	return t.In(time.Local).Format("2006-01-02 15:04:05")
}

func quoteSQLiteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
