// Copyright (c) 2026, Oracle and/or its affiliates.
// Licensed under the Universal Permissive License v 1.0 as shown at https://oss.oracle.com/licenses/upl.

package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oracle/oracle-db-appdev-monitoring/v3/config"
)

type testQueryDriver struct{}

type testQueryConn struct {
	rows driver.Rows
}

type testQueryRows struct {
	read bool
}

type testQueryConnector struct {
	rows driver.Rows
}

var testQueryDriverID atomic.Uint64
var errWarmupConnectionFailed = errors.New("warmup connection failed")

func (testQueryDriver) Open(name string) (driver.Conn, error) {
	return testQueryConn{rows: &testQueryRows{}}, nil
}

func (c testQueryConnector) Connect(context.Context) (driver.Conn, error) {
	rows := c.rows
	if rows == nil {
		rows = &testQueryRows{}
	}
	return testQueryConn{rows: rows}, nil
}

func (testQueryConnector) Driver() driver.Driver {
	return testQueryDriver{}
}

func (testQueryConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("not implemented")
}

func (testQueryConn) Close() error {
	return nil
}

func (testQueryConn) Begin() (driver.Tx, error) {
	return nil, errors.New("not implemented")
}

func (c testQueryConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return c.rows, nil
}

func (r *testQueryRows) Columns() []string {
	return []string{"value"}
}

func (r *testQueryRows) Close() error {
	return nil
}

func (r *testQueryRows) Next(dest []driver.Value) error {
	if r.read {
		return io.EOF
	}
	r.read = true
	dest[0] = "1"
	return nil
}

func openTestQueryDB(t *testing.T) *sql.DB {
	return openTestQueryDBWithRows(t, nil)
}

func openTestQueryDBWithRows(t *testing.T, rows driver.Rows) *sql.DB {
	t.Helper()

	name := "collector-test-query-" + strconv.FormatUint(testQueryDriverID.Add(1), 10)
	sql.Register(name, testQueryDriver{})

	db := sql.OpenDB(testQueryConnector{rows: rows})
	t.Cleanup(func() {
		_ = db.Close()
	})
	return db
}

type partialWarmupFailureConnector struct {
	successfulConnects int64
	connectAttempts    atomic.Int64
}

type partialWarmupFailureConn struct{}

func (c *partialWarmupFailureConnector) Connect(context.Context) (driver.Conn, error) {
	if c.connectAttempts.Add(1) > c.successfulConnects {
		return nil, errWarmupConnectionFailed
	}
	return partialWarmupFailureConn{}, nil
}

func (c *partialWarmupFailureConnector) Driver() driver.Driver {
	return testQueryDriver{}
}

func (partialWarmupFailureConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("not implemented")
}

func (partialWarmupFailureConn) Close() error {
	return nil
}

func (partialWarmupFailureConn) Begin() (driver.Tx, error) {
	return nil, errors.New("not implemented")
}

func (partialWarmupFailureConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(0), nil
}

func (partialWarmupFailureConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &testQueryRows{}, nil
}

func TestMaxOpenConnections(t *testing.T) {
	three, unlimited := 3, 0
	tests := []struct {
		name         string
		maxOpenConns *int
		want         int
	}{
		{name: "default", maxOpenConns: nil, want: 10},
		{name: "configured", maxOpenConns: &three, want: 3},
		{name: "unlimited", maxOpenConns: &unlimited, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &Database{Config: config.DatabaseConfig{ConnectConfig: config.ConnectConfig{MaxOpenConns: tt.maxOpenConns}}}
			if got := d.MaxOpenConnections(); got != tt.want {
				t.Fatalf("expected %d max open connections, got %d", tt.want, got)
			}
		})
	}
}

func TestIsValid(t *testing.T) {
	tests := []struct {
		name         string
		invalidUntil *time.Time
		wantNil      bool
	}{
		{
			name:         "Nil invalidUntil",
			invalidUntil: nil,
			wantNil:      true,
		},
		{
			name:         "Future invalidUntil",
			invalidUntil: func() *time.Time { t := time.Now().Add(time.Minute); return &t }(),
			wantNil:      false,
		},
		{
			name:         "Past invalidUntil",
			invalidUntil: func() *time.Time { t := time.Now().Add(-time.Minute); return &t }(),
			wantNil:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &Database{invalidUntil: tt.invalidUntil}
			result := db.IsValid()
			if tt.wantNil {
				if result != nil {
					t.Fatalf("expected nil retryAfter, got %v", *result)
				}
				return
			}
			if result == nil {
				t.Fatal("expected non-nil retryAfter")
			}
			if *result <= 0 {
				t.Fatalf("expected positive retryAfter, got %v", *result)
			}
		})
	}
}

func TestInvalidate(t *testing.T) {
	db := &Database{}
	backoff := time.Minute
	db.invalidate(backoff)
	if db.invalidUntil == nil {
		t.Fatal("Expected non-nil invalidUntil")
	}
	if time.Now().After(*db.invalidUntil) {
		t.Error("Expected invalidUntil in the future")
	}
}

func TestClearInvalid(t *testing.T) {
	db := &Database{}
	db.invalidate(time.Minute)
	db.clearInvalid()
	if db.invalidUntil != nil {
		t.Fatal("Expected invalidUntil to be cleared")
	}
}

func TestIsClosedDatabaseError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "sql err conn done",
			err:  sql.ErrConnDone,
			want: true,
		},
		{
			name: "closed database text",
			err:  errors.New("sql: database is closed"),
			want: true,
		},
		{
			name: "other error",
			err:  errors.New("other"),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isClosedDatabaseError(tt.err); got != tt.want {
				t.Fatalf("expected %v, got %v", tt.want, got)
			}
		})
	}
}

func TestWarmupConnectionPoolWithNilSessionSetsStartupReadyAndBackoff(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db := &Database{}

	err := db.WarmupConnectionPool(logger, time.Minute)
	if err == nil {
		t.Fatal("expected warmup to fail for nil session")
	}
	if !db.StartupReady() {
		t.Fatal("expected startupReady to be true after warmup attempt")
	}
	if db.IsValid() == nil {
		t.Fatal("expected invalidUntil to be set after warmup failure")
	}
	if got := db.getUp(); got != 0 {
		t.Fatalf("expected database up metric to remain 0, got %v", got)
	}
}

func TestWarmupSessionClosesAcquiredConnectionsAfterPartialFailure(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	connector := &partialWarmupFailureConnector{successfulConnects: 2}
	session := sql.OpenDB(connector)
	t.Cleanup(func() {
		_ = session.Close()
	})
	maxOpenConns := 3
	db := &Database{
		Name:          "db1",
		Config:        config.DatabaseConfig{ConnectConfig: config.ConnectConfig{MaxOpenConns: &maxOpenConns}},
		DatabaseLabel: "database",
	}

	err := db.warmupSession(t.Context(), logger, session)

	if !errors.Is(err, errWarmupConnectionFailed) {
		t.Fatalf("expected warmup connection failure, got %v", err)
	}
	if got := connector.connectAttempts.Load(); got != 3 {
		t.Fatalf("expected initdb plus partial warmup to make 3 connection attempts, got %d", got)
	}
	if got := session.Stats().InUse; got != 0 {
		t.Fatalf("expected acquired warmup connections to be returned to the pool, got %d in use", got)
	}
}

func TestDatabaseStateAccessIsRaceSafe(t *testing.T) {
	db := &Database{
		DatabaseLabel: "database",
	}
	var wg sync.WaitGroup

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if (i+j)%2 == 0 {
					db.invalidate(time.Millisecond)
				} else {
					db.clearInvalid()
				}
				db.setUp(float64((i + j) % 2))
				_ = db.IsValid()
				_ = db.Up()
			}
		}(i)
	}

	wg.Wait()
}

// A query holds the lifecycle read lock until its rows are released. Recording a successful ping must
// not wait for it, or a scrape waits for every query that is still running.
func TestPingDoesNotWaitForRunningQueries(t *testing.T) {
	db := &Database{
		Session: openTestQueryDB(t),
	}
	rows, unlock, err := db.QueryContext(context.Background(), "select 1 from dual")
	if err != nil {
		t.Fatalf("expected query to succeed, got %v", err)
	}
	defer unlock()
	defer rows.Close()

	pinged := make(chan error, 1)
	go func() { pinged <- db.Ping(testLogger(), time.Minute) }()
	select {
	case err := <-pinged:
		if err != nil {
			t.Fatalf("expected ping to succeed, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ping waited for a running query")
	}
	if got := db.Up(); got != 1 {
		t.Fatalf("expected the database to be up after the ping, got %v", got)
	}
}

func TestQueryContextHoldsReadLockUntilUnlock(t *testing.T) {
	db := &Database{
		Session: openTestQueryDB(t),
	}

	rows, unlock, err := db.QueryContext(context.Background(), "select 1 from dual")
	if err != nil {
		t.Fatalf("expected query to succeed, got %v", err)
	}

	locked := make(chan struct{})
	go func() {
		db.reconnectMU.Lock()
		close(locked)
		db.reconnectMU.Unlock()
	}()

	select {
	case <-locked:
		t.Fatal("expected reconnect write lock to wait for active query reader")
	case <-time.After(100 * time.Millisecond):
	}

	if err := rows.Close(); err != nil {
		t.Fatalf("expected rows close to succeed, got %v", err)
	}
	unlock()

	select {
	case <-locked:
	case <-time.After(time.Second):
		t.Fatal("expected reconnect write lock to proceed after query reader released lock")
	}
}

func TestRetireCredentialsClosesFailedPoolAndRetainsReplacement(t *testing.T) {
	failed := openTestQueryDB(t)
	replacement := openTestQueryDB(t)
	d := &Database{Session: failed, up: 1}
	d.retireCredentials(failed, time.Minute)
	if d.Session != nil || d.Up() != 0 || d.IsValid() == nil {
		t.Fatal("failed credential pool was not retired with backoff")
	}
	if err := failed.Ping(); err == nil {
		t.Fatal("failed pool remains open")
	}
	d.Session = replacement
	d.clearInvalid()
	d.setUp(1)
	d.retireCredentials(failed, time.Minute)
	if d.Session != replacement || d.Up() != 1 || d.IsValid() != nil {
		t.Fatal("stale authentication failure retired the replacement pool")
	}
}

func TestReconnectHonorsBackoffWithoutResolvingCredentials(t *testing.T) {
	d := &Database{}
	d.invalidate(time.Minute)
	if err := d.Ping(testLogger(), time.Minute); !errors.Is(err, ErrConnectionNotReady) {
		t.Fatalf("expected backoff before connection attempt, got %v", err)
	}
}

type testPingConnector struct {
	testQueryConnector
	ping func(context.Context) error
}

func (c testPingConnector) Connect(context.Context) (driver.Conn, error) {
	return testPingConn{ping: c.ping}, nil
}

type testPingConn struct {
	testQueryConn
	ping func(context.Context) error
}

func (c testPingConn) Ping(ctx context.Context) error { return c.ping(ctx) }

func TestPingBackoffRenewsAfterFailedRetryAndClearsOnSuccess(t *testing.T) {
	const backoff = time.Minute
	pingErr := fmt.Errorf("connect: %w", context.DeadlineExceeded)
	started := make(chan struct{})
	release := make(chan struct{})
	var attempts atomic.Int32
	session := sql.OpenDB(testPingConnector{ping: func(ctx context.Context) error {
		switch attempts.Add(1) {
		case 1:
			return pingErr
		case 2:
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return pingErr
		default:
			return nil
		}
	}})
	t.Cleanup(func() { _ = session.Close() })
	d := &Database{Session: session, up: 1}
	logger := testLogger()
	if err := d.Ping(logger, backoff); !errors.Is(err, pingErr) || d.Up() != 0 || d.IsValid() == nil {
		t.Fatalf("initial failure did not enter backoff: %v", err)
	}
	if err := d.Ping(logger, backoff); !errors.Is(err, ErrConnectionNotReady) {
		t.Fatalf("ping during backoff: %v", err)
	}

	d.invalidate(-time.Second)
	retry := make(chan error, 1)
	go func() { retry <- d.Ping(logger, backoff) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("retry did not start after backoff expired")
	}
	err := d.Ping(logger, backoff)
	close(release)
	if !errors.Is(err, ErrConnectionNotReady) {
		t.Fatalf("concurrent ping started during retry: %v", err)
	}
	if err := <-retry; !errors.Is(err, pingErr) || d.IsValid() == nil {
		t.Fatalf("failed retry did not renew backoff: %v", err)
	}
	if err := d.Ping(logger, backoff); !errors.Is(err, ErrConnectionNotReady) {
		t.Fatalf("ping during renewed backoff: %v", err)
	}

	d.invalidate(-time.Second)
	if err := d.Ping(logger, backoff); err != nil || d.Up() != 1 || d.invalidUntil != nil {
		t.Fatalf("successful retry did not clear backoff: %v", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("ping attempts = %d, want 3", got)
	}
}

func TestEnsureSessionReusesConcurrentReplacement(t *testing.T) {
	d := &Database{Config: config.DatabaseConfig{PasswordFile: filepath.Join(t.TempDir(), "missing-password")}}
	if err := d.WarmupConnectionPool(testLogger(), 0); !errors.Is(err, errDatabaseSessionNotInitialized) {
		t.Fatalf("expected a missing startup session, got %v", err)
	}
	d.reconnectAttemptMU.Lock()
	err := d.EnsureSession(t.Context())
	d.reconnectAttemptMU.Unlock()
	if !errors.Is(err, ErrConnectionNotReady) {
		t.Fatalf("expected a concurrent recovery to skip acquisition, got %v", err)
	}
	d.Session = openTestQueryDB(t)
	// The second caller saw a missing handle before the first installed it.
	d.reconnectAttemptMU.Lock()
	err = d.reconnectLocked(t.Context(), testLogger(), time.Minute, nil)
	d.reconnectAttemptMU.Unlock()
	if err != nil {
		t.Fatalf("replacing an already recovered pool retried credential lookup: %v", err)
	}
	_, release, err := d.ConnectionContext(t.Context())
	if err != nil {
		t.Fatalf("acquiring from the replacement pool: %v", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
}
