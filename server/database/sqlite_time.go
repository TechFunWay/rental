package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"time"

	sqlite3 "github.com/mattn/go-sqlite3"
)

// SQLite 的 datetime 列统一按「本地墙钟」存储为 `YYYY-MM-DD HH:mm:ss`。
//
// 背景：GORM 的 SQLite 方言直接把 time.Time 交给 mattn/go-sqlite3，
// 驱动默认序列化成 `2006-01-02 15:04:05.999999999-07:00`，既带小数秒又带
// 时区后缀，与应用统一的 `YYYY-MM-DD HH:mm:ss` 不一致。这里用驱动包装层
// 集中处理，模型和业务代码仍然使用 time.Time，不改动表结构与 JSON 接口。
//
// 读写口径：
//   - 写入（含查询参数）：统一转为服务器本地时区，按秒级墙钟标准格式落库；
//   - 读取：标准格式没有时区后缀，驱动会按 UTC 解析成 time.Time，包装层把
//     时钟原样还原为 time.Local。旧备份里带 `+08:00` 后缀的值驱动解析成固定
//     时区，包装层原样保留；旧备份里偏移为 0 的值在驱动解析后与「无时区标准
//     格式」无法区分，因此旧库必须先由 0.16.0 升级迁移归一（启动时在对外
//     服务前执行），不能拿未迁移的旧库直接读业务数据。
const (
	sqliteWallClockDriverName = "sqlite3_wallclock"
	sqliteWallClockLayout     = "2006-01-02 15:04:05"
	sqliteZeroDateTime        = "0001-01-01 00:00:00"
)

func init() {
	sql.Register(sqliteWallClockDriverName, &wallClockDriver{base: &sqlite3.SQLiteDriver{}})
}

type wallClockDriver struct {
	base driver.Driver
}

func (d *wallClockDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	return &wallClockConn{Conn: conn}, nil
}

type wallClockConn struct {
	driver.Conn
}

func (c *wallClockConn) Prepare(query string) (driver.Stmt, error) {
	stmt, err := c.Conn.Prepare(query)
	if err != nil {
		return nil, err
	}
	return &wallClockStmt{Stmt: stmt}, nil
}

func (c *wallClockConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	var (
		stmt driver.Stmt
		err  error
	)
	if pc, ok := c.Conn.(driver.ConnPrepareContext); ok {
		stmt, err = pc.PrepareContext(ctx, query)
	} else {
		stmt, err = c.Conn.Prepare(query)
	}
	if err != nil {
		return nil, err
	}
	return &wallClockStmt{Stmt: stmt}, nil
}

func (c *wallClockConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if bt, ok := c.Conn.(driver.ConnBeginTx); ok {
		return bt.BeginTx(ctx, opts)
	}
	return c.Conn.Begin()
}

func (c *wallClockConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	execer, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	return execer.ExecContext(ctx, query, normalizeDriverArgs(args))
}

func (c *wallClockConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	queryer, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	rows, err := queryer.QueryContext(ctx, query, normalizeDriverArgs(args))
	if err != nil {
		return nil, err
	}
	return &wallClockRows{Rows: rows}, nil
}

func (c *wallClockConn) Ping(ctx context.Context) error {
	if pinger, ok := c.Conn.(driver.Pinger); ok {
		return pinger.Ping(ctx)
	}
	return nil
}

func (c *wallClockConn) ResetSession(ctx context.Context) error {
	if resetter, ok := c.Conn.(driver.SessionResetter); ok {
		return resetter.ResetSession(ctx)
	}
	return nil
}

func (c *wallClockConn) IsValid() bool {
	if validator, ok := c.Conn.(driver.Validator); ok {
		return validator.IsValid()
	}
	return true
}

type wallClockStmt struct {
	driver.Stmt
}

func (s *wallClockStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), valuesToNamed(args))
}

func (s *wallClockStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), valuesToNamed(args))
}

func (s *wallClockStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	args = normalizeDriverArgs(args)
	if execer, ok := s.Stmt.(driver.StmtExecContext); ok {
		return execer.ExecContext(ctx, args)
	}
	return s.Stmt.Exec(namedToValues(args))
}

func (s *wallClockStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	args = normalizeDriverArgs(args)
	var (
		rows driver.Rows
		err  error
	)
	if queryer, ok := s.Stmt.(driver.StmtQueryContext); ok {
		rows, err = queryer.QueryContext(ctx, args)
	} else {
		rows, err = s.Stmt.Query(namedToValues(args))
	}
	if err != nil {
		return nil, err
	}
	return &wallClockRows{Rows: rows}, nil
}

type wallClockRows struct {
	driver.Rows
}

func (r *wallClockRows) Next(dest []driver.Value) error {
	if err := r.Rows.Next(dest); err != nil {
		return err
	}
	for i, value := range dest {
		if t, ok := value.(time.Time); ok {
			dest[i] = restoreWallClockTime(t)
		}
	}
	return nil
}

func normalizeDriverArgs(args []driver.NamedValue) []driver.NamedValue {
	hasTime := false
	for _, arg := range args {
		if _, ok := arg.Value.(time.Time); ok {
			hasTime = true
			break
		}
	}
	if !hasTime {
		return args
	}
	out := make([]driver.NamedValue, len(args))
	copy(out, args)
	for i := range out {
		if t, ok := out[i].Value.(time.Time); ok {
			out[i].Value = formatWallClockTime(t)
		}
	}
	return out
}

func valuesToNamed(values []driver.Value) []driver.NamedValue {
	out := make([]driver.NamedValue, len(values))
	for i, value := range values {
		out[i] = driver.NamedValue{Ordinal: i + 1, Value: value}
	}
	return out
}

func namedToValues(args []driver.NamedValue) []driver.Value {
	out := make([]driver.Value, len(args))
	for i, arg := range args {
		out[i] = arg.Value
	}
	return out
}

func formatWallClockTime(t time.Time) string {
	if isZeroWallClock(t) {
		return sqliteZeroDateTime
	}
	return t.In(time.Local).Format(sqliteWallClockLayout)
}

func restoreWallClockTime(t time.Time) time.Time {
	if isZeroWallClock(t) {
		return time.Time{}
	}
	// 标准格式没有时区信息，go-sqlite3 会把它按 UTC 解析；这里把墙钟字段
	// 原样挂回本地时区。带时区后缀的旧数据解析出来不是 time.UTC，保持原值。
	if t.Location() == time.UTC {
		return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.Local)
	}
	return t
}

func isZeroWallClock(t time.Time) bool {
	if t.IsZero() {
		return true
	}
	return t.Year() == 1 && t.Month() == time.January && t.Day() == 1 &&
		t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0
}
