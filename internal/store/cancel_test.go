package store

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sqlite "modernc.org/sqlite"
)

// gateSQL is a statement that runs until the test's gate lets it go.
const gateSQL = "SELECT semper_test_gate()"

// TestTheDriverNeverSeesACancellableContext: the store's rule (DECISIONS
// 166). When the driver gets a context that can be cancelled, it watches it
// from a goroutine of its own (interruptOnDone), and in modernc.org/sqlite
// v1.36.1 that goroutine can outlive the call (GitLab issue #241): its
// interrupt can land on the next statement on the connection, and it reads
// the connection while database/sql closes it, the data race that made
// TestCancelledReadsNeverLeaveAStaleConnection in internal/api fail under
// load. So no such goroutine may exist while a statement runs, whichever way
// the statement came in, and a statement that has started runs to its end.
func TestTheDriverNeverSeesACancellableContext(t *testing.T) {
	newGate(t) // registers the function before the store opens its connections
	db := openTest(t, testPath(t), Options{})
	bg := context.Background()
	tests := []struct {
		name string
		pool *sql.DB
		run  func(ctx context.Context, pool *sql.DB) error
		// ranToEnd: the call reports the statement's own outcome, so it must
		// succeed. Rows report the caller's cancel instead (database/sql).
		ranToEnd bool
	}{
		{"query on the read pool", db.Reader(), func(ctx context.Context, p *sql.DB) error {
			var n int
			return p.QueryRowContext(ctx, gateSQL).Scan(&n)
		}, false},
		{"exec on a held read connection", db.Reader(), func(ctx context.Context, p *sql.DB) error {
			conn, err := p.Conn(bg)
			if err != nil {
				return err
			}
			defer conn.Close()
			_, err = conn.ExecContext(ctx, gateSQL)
			return err
		}, true},
		{"prepared query on the read pool", db.Reader(), func(ctx context.Context, p *sql.DB) error {
			stmt, err := p.PrepareContext(ctx, gateSQL)
			if err != nil {
				return err
			}
			defer stmt.Close()
			var n int
			return stmt.QueryRowContext(ctx).Scan(&n)
		}, false},
		{"exec in a write transaction", db.Writer(), func(ctx context.Context, p *sql.DB) error {
			tx, err := p.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			_, err = tx.ExecContext(ctx, gateSQL)
			return err
		}, true},
		{"prepared exec on the writer", db.Writer(), func(ctx context.Context, p *sql.DB) error {
			stmt, err := p.PrepareContext(ctx, gateSQL)
			if err != nil {
				return err
			}
			defer stmt.Close()
			_, err = stmt.ExecContext(ctx)
			return err
		}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newGate(t)
			ctx, cancel := context.WithCancel(bg)
			defer cancel()
			returned := make(chan error, 1)
			go func() { returned <- tt.run(ctx, tt.pool) }()
			select {
			case <-g.entered:
			case err := <-returned:
				t.Fatalf("the statement ended before it reached the gate: %v", err)
			case <-time.After(10 * time.Second):
				close(g.release)
				t.Fatal("the statement did not start")
			}

			if goroutinesContain("modernc.org/sqlite.interruptOnDone") {
				t.Error("the driver is watching the caller's context while the statement runs")
			}
			cancel()
			close(g.release)
			select {
			case err := <-returned:
				if tt.ranToEnd && err != nil {
					t.Errorf("a statement cancelled after it started: %v, want it run to its end", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the statement did not return")
			}
			var one int
			if err := tt.pool.QueryRowContext(bg, "SELECT 1").Scan(&one); err != nil || one != 1 {
				t.Errorf("the pool after a cancelled statement: %d, %v", one, err)
			}
		})
	}
}

func TestDetachDropsTheCancelAndKeepsTheValues(t *testing.T) {
	type key struct{}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "v"))
	got, err := detach(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Done() != nil {
		t.Error("the detached context can still be cancelled")
	}
	if got.Value(key{}) != "v" {
		t.Error("the detached context lost the caller's values")
	}
	cancel()
	if got.Err() != nil {
		t.Errorf("the detached context ended with its parent: %v", got.Err())
	}
	// A caller already gone starts nothing: no statement after its cancel.
	if _, err := detach(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("detach of a cancelled context: %v, want context.Canceled", err)
	}
}

// gate is the SQL function semper_test_gate(): it closes entered when a
// statement calls it and returns once release is closed.
type gate struct {
	entered, release chan struct{}
	once             sync.Once
}

var (
	registerGate sync.Once
	gateMu       sync.Mutex
	current      *gate
)

// newGate registers semper_test_gate() on first use, for connections opened
// afterwards, and arms a fresh gate for this test.
func newGate(t *testing.T) *gate {
	t.Helper()
	registerGate.Do(func() {
		err := sqlite.RegisterScalarFunction("semper_test_gate", 0,
			func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
				gateMu.Lock()
				g := current
				gateMu.Unlock()
				g.once.Do(func() { close(g.entered) })
				<-g.release
				return int64(1), nil
			})
		if err != nil {
			t.Fatalf("register semper_test_gate: %v", err)
		}
	})
	g := &gate{entered: make(chan struct{}), release: make(chan struct{})}
	gateMu.Lock()
	current = g
	gateMu.Unlock()
	return g
}

// goroutinesContain reports whether any goroutine's stack mentions s.
func goroutinesContain(s string) bool {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return bytes.Contains(buf[:n], []byte(s))
		}
		buf = make([]byte, 2*len(buf))
	}
}

// TestCloseWaitsForAConnectionBeingOpened: database/sql opens connections
// on its own goroutine too (to refill the pool after one is thrown away, as
// readTx does after a cancel), and DB.Close does not wait for that. A late
// open then touched the database files after Close returned: it made the
// WAL files the writer's close had removed, and a test's temp directory could
// not be removed ("directory not empty"). Close waits, and nothing opens
// after it.
func TestCloseWaitsForAConnectionBeingOpened(t *testing.T) {
	d := &slowDriver{entered: make(chan struct{}), release: make(chan struct{})}
	db := sql.OpenDB(&steadyConnector{dsn: "test", drv: d})
	opened := make(chan error, 1)
	go func() {
		conn, err := db.Conn(context.Background())
		if err == nil {
			conn.Close()
		}
		opened <- err
	}()
	<-d.entered

	closed := make(chan error, 1)
	go func() { closed <- db.Close() }()
	early := false
	select {
	case <-closed:
		early = true
		t.Error("Close returned while a connection was still being opened")
	case <-time.After(250 * time.Millisecond):
	}
	close(d.release)
	if !early {
		select {
		case <-closed:
		case <-time.After(10 * time.Second):
			t.Fatal("Close did not return once the open was done")
		}
	}
	if err := <-opened; err == nil {
		t.Error("a connection opened during Close was handed out")
	}
	if !d.conn.closed.Load() {
		t.Error("a connection opened during Close was left open")
	}
	if d.opens.Load() != 1 {
		t.Errorf("opens = %d, want 1", d.opens.Load())
	}
}

// slowDriver opens one connection, after entered is closed and release is.
type slowDriver struct {
	entered, release chan struct{}
	opens            atomic.Int32
	conn             fakeConn
}

func (d *slowDriver) Open(string) (driver.Conn, error) {
	if d.opens.Add(1) == 1 {
		close(d.entered)
		<-d.release
	}
	return &d.conn, nil
}

type fakeConn struct{ closed atomic.Bool }

func (c *fakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("fake") }
func (c *fakeConn) Close() error                        { c.closed.Store(true); return nil }
func (c *fakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("fake") }
