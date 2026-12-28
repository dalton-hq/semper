package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
)

// The driver never sees a context that can be cancelled (DECISIONS 166).
//
// Given one, modernc.org/sqlite watches it from a goroutine of its own and
// calls sqlite3_interrupt when it is done. Up to v1.42.1 that goroutine can
// outlive the statement call (https://gitlab.com/cznic/sqlite/-/issues/241,
// fixed in v1.42.2 by https://gitlab.com/cznic/sqlite/-/merge_requests/86):
// its interrupt can then land on the next, unrelated statement on the
// connection, and it reads the connection while database/sql closes it, a
// data race that `go test -race` reports. When it fires after a query has its
// first row, v1.36.1 also drops the rows unclosed, so the connection keeps an
// old read snapshot (fixed in v1.40.1). Semper is on v1.36.1 (DECISIONS 036);
// every fixed release brings new license files to accept first.
//
// So every statement runs to its end, and a cancel takes effect before the
// next one starts. Semper's statements are local and take milliseconds.
// database/sql still honors the context while it waits for a connection,
// while rows are read and for a transaction.

// steadyConnector opens driver connections that get only detached contexts.
//
// It is also the pool's io.Closer, which DB.Close calls last. database/sql
// opens some connections on a goroutine of its own (to refill the pool after
// one is thrown away, as readTx does after a cancel) and DB.Close does not
// wait for them, so a late open could touch the database files after Close
// returned. Close waits for any open under way, and none starts after it.
type steadyConnector struct {
	dsn string
	drv driver.Driver

	mu      sync.Mutex
	closed  bool
	opening sync.WaitGroup
}

// errClosed: the pool is closed, so no connection opens.
var errClosed = errors.New("the database is closed")

// newSteadyConnector wraps the registered "sqlite" driver for dsn.
func newSteadyConnector(dsn string) (*steadyConnector, error) {
	db, err := sql.Open("sqlite", dsn) // opens no connection
	if err != nil {
		return nil, err
	}
	drv := db.Driver()
	if err := db.Close(); err != nil {
		return nil, err
	}
	return &steadyConnector{dsn: dsn, drv: drv}, nil
}

func (c *steadyConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := c.startOpen(ctx); err != nil {
		return nil, err
	}
	defer c.opening.Done()
	conn, err := c.drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	if c.isClosed() {
		conn.Close()
		return nil, errClosed
	}
	sc, ok := conn.(sqliteConn)
	if !ok {
		conn.Close()
		return nil, fmt.Errorf("sqlite connection %T lacks a method the store wraps", conn)
	}
	return steadyConn{sc}, nil
}

func (c *steadyConnector) Driver() driver.Driver { return c.drv }

// Close refuses new connections and waits for those being opened.
func (c *steadyConnector) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.opening.Wait()
	return nil
}

func (c *steadyConnector) startOpen(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.opening.Add(1)
	return nil
}

func (c *steadyConnector) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// sqliteConn is what modernc.org/sqlite's connection implements and
// database/sql uses. steadyConn overrides each method that takes a context.
type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

type steadyConn struct{ sqliteConn }

func (c steadyConn) Prepare(query string) (driver.Stmt, error) {
	return steadyStmtOf(c.sqliteConn.Prepare(query))
}

func (c steadyConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	ctx, err := detach(ctx)
	if err != nil {
		return nil, err
	}
	return steadyStmtOf(c.sqliteConn.PrepareContext(ctx, query))
}

func (c steadyConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	ctx, err := detach(ctx)
	if err != nil {
		return nil, err
	}
	return c.sqliteConn.BeginTx(ctx, opts)
}

func (c steadyConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	ctx, err := detach(ctx)
	if err != nil {
		return nil, err
	}
	return c.sqliteConn.ExecContext(ctx, query, args)
}

func (c steadyConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	ctx, err := detach(ctx)
	if err != nil {
		return nil, err
	}
	return c.sqliteConn.QueryContext(ctx, query, args)
}

func (c steadyConn) Ping(ctx context.Context) error {
	ctx, err := detach(ctx)
	if err != nil {
		return err
	}
	return c.sqliteConn.Ping(ctx)
}

// ResetSession runs no statement but checks the connection, so it always
// reaches the driver, without the cancel.
func (c steadyConn) ResetSession(ctx context.Context) error {
	return c.sqliteConn.ResetSession(context.WithoutCancel(ctx))
}

// sqliteStmt is what modernc.org/sqlite's statement implements.
type sqliteStmt interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
}

type steadyStmt struct{ sqliteStmt }

func steadyStmtOf(st driver.Stmt, err error) (driver.Stmt, error) {
	if err != nil {
		return nil, err
	}
	ss, ok := st.(sqliteStmt)
	if !ok {
		st.Close()
		return nil, fmt.Errorf("sqlite statement %T lacks a method the store wraps", st)
	}
	return steadyStmt{ss}, nil
}

func (s steadyStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	ctx, err := detach(ctx)
	if err != nil {
		return nil, err
	}
	return s.sqliteStmt.ExecContext(ctx, args)
}

func (s steadyStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	ctx, err := detach(ctx)
	if err != nil {
		return nil, err
	}
	return s.sqliteStmt.QueryContext(ctx, args)
}

// detach returns ctx without its cancel, for the driver, or ctx's error when
// it is already done, so a caller that is gone starts no new statement.
func detach(ctx context.Context) (context.Context, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return context.WithoutCancel(ctx), nil
}
