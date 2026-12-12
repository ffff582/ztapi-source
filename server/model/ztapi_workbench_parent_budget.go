package model

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrZTAPIWorkbenchParentBudget = fmt.Errorf("workbench parent budget unavailable: %w", ErrZTAPIWorkbenchBudget)
	ErrZTAPIWorkbenchParentLimit  = fmt.Errorf("fixed parent budget limit reached: %w", ErrZTAPIWorkbenchTaskLimit)
)

type ZTAPIWorkbenchParentBudget struct {
	ID         string    `gorm:"type:varchar(36);primaryKey"`
	UserID     int       `gorm:"not null;index"`
	LimitQuota int64     `gorm:"type:bigint;not null"`
	CreatedAt  time.Time `gorm:"not null"`
	UpdatedAt  time.Time
}

func (ZTAPIWorkbenchParentBudget) TableName() string { return "ztapi_workbench_parent_budgets" }

type ZTAPIWorkbenchParentTaskLink struct {
	TaskID    string    `gorm:"type:varchar(36);primaryKey"`
	ParentID  string    `gorm:"type:varchar(36);not null;index"`
	UserID    int       `gorm:"not null;index"`
	Model     string    `gorm:"type:varchar(200);not null"`
	CreatedAt time.Time `gorm:"not null"`
}

func (ZTAPIWorkbenchParentTaskLink) TableName() string { return "ztapi_workbench_parent_task_links" }

type ZTAPIWorkbenchParentScope struct {
	ID         string
	LimitQuota int64
}

func (s ZTAPIWorkbenchParentScope) Valid() bool {
	if s.ID == "" && s.LimitQuota == 0 {
		return true
	}
	return workbenchTaskPattern.MatchString(s.ID) && s.LimitQuota >= 1 && s.LimitQuota <= maxBalanceLedgerQuota
}

// lockZTAPIWorkbenchParentTx MUST run as the very first lock in
// ztapiSettlementTransaction (ParentBudget -> WorkbenchTask -> Settlement -> User -> Token)
// with zero external I/O while SQL locks are held.
func lockZTAPIWorkbenchParentTx(tx *gorm.DB, parent ZTAPIWorkbenchParentScope, userID int) (int64, error) {
	if parent.ID == "" {
		return 0, nil
	}
	if !tx.Migrator().HasTable(&ZTAPIWorkbenchParentBudget{}) || !tx.Migrator().HasTable(&ZTAPIWorkbenchParentTaskLink{}) {
		return 0, ErrZTAPISettlementInvalid
	}
	now := time.Now().UTC()
	seed := ZTAPIWorkbenchParentBudget{
		ID:         parent.ID,
		UserID:     userID,
		LimitQuota: parent.LimitQuota,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
		return 0, err
	}
	var locked ZTAPIWorkbenchParentBudget
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", parent.ID).Take(&locked).Error; err != nil {
		return 0, err
	}
	if locked.UserID != userID || locked.LimitQuota < 1 {
		return 0, ErrZTAPISettlementConflict
	}
	return min(parent.LimitQuota, locked.LimitQuota), nil
}

// bindZTAPIWorkbenchParentTaskTx runs immediately after locking ZTAPIWorkbenchTask.
// Once a child task is bound to a parent budget, it can never switch parents or
// omit parent_task to escape parent cumulative accounting.
func bindZTAPIWorkbenchParentTaskTx(tx *gorm.DB, parent ZTAPIWorkbenchParentScope, taskID string, userID int, publicModel string) error {
	if parent.ID == "" {
		if !tx.Migrator().HasTable(&ZTAPIWorkbenchParentTaskLink{}) {
			return nil
		}
		var existing ZTAPIWorkbenchParentTaskLink
		err := tx.Where("task_id = ?", taskID).Take(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return ErrZTAPISettlementConflict
	}
	link := ZTAPIWorkbenchParentTaskLink{
		TaskID:    taskID,
		ParentID:  parent.ID,
		UserID:    userID,
		Model:     publicModel,
		CreatedAt: time.Now().UTC(),
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&link).Error; err != nil {
		return err
	}
	var saved ZTAPIWorkbenchParentTaskLink
	if err := tx.Where("task_id = ?", taskID).Take(&saved).Error; err != nil {
		return err
	}
	if saved.ParentID != parent.ID || saved.UserID != userID || saved.Model != publicModel {
		return ErrZTAPISettlementConflict
	}
	return nil
}

func checkZTAPIWorkbenchParentRoomTx(tx *gorm.DB, parentID string, activeParentLimit int64, inputs []ZTAPIRequestSettlement) error {
	if parentID == "" {
		return nil
	}
	var parentUsage struct {
		SpentQuota   int64
		OverrunCount int64
	}
	if err := tx.Table("ztapi_request_settlements AS s").
		Joins("INNER JOIN ztapi_workbench_parent_task_links AS l ON l.task_id = s.workbench_task_id").
		Select(`COALESCE(SUM(CASE WHEN s.status = ? THEN s.charged_quota ELSE s.reserved_quota END), 0) AS spent_quota,
			COUNT(CASE WHEN s.status = ? AND s.charged_quota > s.reserved_quota THEN 1 END) AS overrun_count`,
			ZTAPISettlementSettled, ZTAPISettlementSettled).
		Where("l.parent_id = ? AND s.status <> ?", parentID, ZTAPISettlementReleased).
		Scan(&parentUsage).Error; err != nil {
		return err
	}
	if parentUsage.OverrunCount != 0 {
		return ErrZTAPIWorkbenchParentBudget
	}
	maxBatch := activeParentLimit
	for _, input := range inputs {
		if input.ReservedQuota > maxBatch {
			return ErrZTAPIWorkbenchParentLimit
		}
		maxBatch -= input.ReservedQuota
	}
	remaining := activeParentLimit - parentUsage.SpentQuota
	for _, input := range inputs {
		if input.ReservedQuota > remaining {
			return ErrZTAPIWorkbenchParentBudget
		}
		remaining -= input.ReservedQuota
	}
	return nil
}
