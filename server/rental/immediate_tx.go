package rental

import (
	"context"
	"database/sql"
	"errors"

	"gorm.io/gorm"
)

// immediateTxContextKey 标记当前 GORM 句柄已经处在 BEGIN IMMEDIATE 事务内。
// GORM 的普通 Transaction 使用延迟事务，读后写之间仍可能被其它连接插入，
// 因此账单/资金写入口统一走 withImmediateTx，把冲突检查与写入锁定在同一
// SQLite 写事务里。context 会随 GORM Statement 克隆传递，嵌套调用可安全复用。
type immediateTxContextKey struct{}

// immediateTxConn 让 GORM 认出当前句柄已处在事务中，嵌套 db.Transaction 会使用
// SAVEPOINT，而不是在同一个连接上再发 BEGIN。真正提交/回滚仍由 withImmediateTx。
type immediateTxConn struct {
	*sql.Conn
}

func (*immediateTxConn) Commit() error   { return nil }
func (*immediateTxConn) Rollback() error { return nil }

func inImmediateTx(db *gorm.DB) bool {
	if db == nil || db.Statement == nil || db.Statement.Context == nil {
		return false
	}
	open, _ := db.Statement.Context.Value(immediateTxContextKey{}).(bool)
	return open
}

// withImmediateTx 在 SQLite 上先拿写锁再执行 fn。不能直接使用 db.Transaction：
// mattn/go-sqlite3 的 BeginTx 忽略 sql.TxOptions，默认仍是 BEGIN（deferred），
// 两个请求可能都读到旧值后再互相覆盖。这里显式发送 BEGIN IMMEDIATE，并
// 用 SkipDefaultTransaction 阻止 GORM 的 Create/Update 再开嵌套事务。
// immediateTxConn 同时让显式嵌套 db.Transaction 使用 SAVEPOINT，兼容自定义表
// 分摊等既有事务助手。
//
// 已处在调用方事务（例如登记租户/自动出账）时不再重复 BEGIN；普通事务的
// 生命周期仍由原调用方负责。非 SQLite 数据库回退到 GORM 标准事务。
func withImmediateTx(db *gorm.DB, fn func(*gorm.DB) error) error {
	if db == nil {
		return errors.New("database is nil")
	}
	if fn == nil {
		return errors.New("transaction callback is nil")
	}
	if inImmediateTx(db) {
		return fn(db)
	}
	if _, ok := db.Statement.ConnPool.(gorm.TxCommitter); ok {
		return fn(db)
	}
	if db.Dialector.Name() != "sqlite" {
		return db.Transaction(fn)
	}

	return db.Connection(func(connDB *gorm.DB) error {
		if err := connDB.Exec("BEGIN IMMEDIATE").Error; err != nil {
			return err
		}
		conn, ok := connDB.Statement.ConnPool.(*sql.Conn)
		if !ok {
			_ = connDB.Exec("ROLLBACK").Error
			return errors.New("sqlite immediate transaction did not bind a dedicated connection")
		}
		connDB.Statement.ConnPool = &immediateTxConn{Conn: conn}
		committed := false
		defer func() {
			if !committed {
				_ = connDB.Exec("ROLLBACK").Error
			}
		}()

		ctx := context.WithValue(connDB.Statement.Context, immediateTxContextKey{}, true)
		tx := connDB.Session(&gorm.Session{SkipDefaultTransaction: true, NewDB: true}).WithContext(ctx)
		if err := fn(tx); err != nil {
			return err
		}
		if err := connDB.Exec("COMMIT").Error; err != nil {
			return err
		}
		committed = true
		return nil
	})
}
