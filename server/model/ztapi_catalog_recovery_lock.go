package model

import (
	"context"
	"database/sql"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// WithZTAPICatalogRecoveryLock acquires the same exclusive persisted locks as
// catalog writes, without creating a missing lock row or changing catalog data.
func WithZTAPICatalogRecoveryLock(ctx context.Context, db *gorm.DB, fn func(*gorm.DB) error) error {
	if ctx == nil || db == nil || fn == nil {
		return errors.New("missing catalog recovery authority")
	}
	ztapiCatalogWriteMu.Lock()
	defer ztapiCatalogWriteMu.Unlock()
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		var row ZTAPICatalogLock
		if err := tx.Clauses(lock).First(&row, 1).Error; err != nil {
			return err
		}
		var ids []int
		if err := tx.Clauses(lock).Model(&ZTAPIModelConfig{}).Order("id ASC").Pluck("id", &ids).Error; err != nil {
			return err
		}
		return fn(tx)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}
