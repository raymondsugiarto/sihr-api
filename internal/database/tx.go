package database

import (
	"context"
	"fmt"

	"gorm.io/gorm"
)

type txKey struct{}

// Transactor runs fn in one database transaction. Repositories called with the ctx passed to fn
// join that transaction (see Conn), so a use case spanning several modules commits atomically.
type Transactor struct {
	db *gorm.DB
}

// NewTransactor wraps db.
func NewTransactor(db *gorm.DB) *Transactor { return &Transactor{db: db} }

// InTx runs fn inside a transaction; a nested call reuses the outer transaction.
func (t *Transactor) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return fn(ctx)
	}
	err := t.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, txKey{}, tx))
	})
	if err != nil {
		return fmt.Errorf("transaction: %w", err)
	}
	return nil
}

// Conn returns the transaction bound to ctx, or db when there is none, with ctx attached.
func Conn(ctx context.Context, db *gorm.DB) *gorm.DB {
	if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return tx.WithContext(ctx)
	}
	return db.WithContext(ctx)
}

// NoopTransactor runs fn directly. For service tests with in-memory repositories.
type NoopTransactor struct{}

// InTx calls fn with ctx.
func (NoopTransactor) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}
