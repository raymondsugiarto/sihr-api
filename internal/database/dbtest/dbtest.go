// Package dbtest provides a GORM handle that never touches a database: statements are built in
// DryRun mode and captured, so tests can assert the SQL real repositories generate (e.g. that every
// tenant-owned query carries the caller's tenant_id).
package dbtest

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// Recorder captures every SQL statement GORM builds.
type Recorder struct {
	mu   sync.Mutex
	stmt []string
}

// LogMode implements logger.Interface.
func (r *Recorder) LogMode(logger.LogLevel) logger.Interface { return r }

// Info implements logger.Interface.
func (r *Recorder) Info(context.Context, string, ...any) {}

// Warn implements logger.Interface.
func (r *Recorder) Warn(context.Context, string, ...any) {}

// Error implements logger.Interface.
func (r *Recorder) Error(context.Context, string, ...any) {}

// Trace records the statement.
func (r *Recorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	r.mu.Lock()
	r.stmt = append(r.stmt, sql)
	r.mu.Unlock()
}

// Statements returns and clears the captured statements.
func (r *Recorder) Statements() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.stmt
	r.stmt = nil
	return out
}

// Joined returns every captured statement joined by newlines (and clears them).
func (r *Recorder) Joined() string { return strings.Join(r.Statements(), "\n") }

// DryRun returns a GORM handle in DryRun mode plus its statement recorder.
func DryRun(t *testing.T) (*gorm.DB, *Recorder) {
	t.Helper()
	rec := &Recorder{}
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: "host=127.0.0.1 port=1 user=x dbname=x sslmode=disable"}), &gorm.Config{
		DryRun: true, DisableAutomaticPing: true, Logger: rec, SkipDefaultTransaction: true,
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
	})
	if err != nil {
		t.Fatalf("open dry-run gorm: %v", err)
	}
	return db, rec
}
