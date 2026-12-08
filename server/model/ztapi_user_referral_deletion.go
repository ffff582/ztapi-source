package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var (
	ErrZTAPIReferralAccountClosureNeedsReview = errors.New("该账号仍有推广财务记录或历史邀请关系，请先联系客服人工关闭核对，不能直接删除")
	ErrZTAPIAccountHasActiveSettlements       = errors.New("该账号仍有在途预扣或待核对账单，不能删除账号")
	ErrZTAPIAccountHasActiveTopUps            = errors.New("该账号仍有处理中或待确认的充值订单，不能删除账号")
	ErrZTAPIAccountHasFinancialHistory        = errors.New("该账号存在历史账单或余额流水，禁止物理硬删除，请使用软删除或停用账号")
)

func checkZTAPIUserFinancialDeletionGuards(tx *gorm.DB, userID int, hard bool) error {
	var count int64
	if tx.Migrator().HasTable(&ZTAPIRequestSettlement{}) {
		if err := tx.Model(&ZTAPIRequestSettlement{}).
			Where("user_id = ? AND status IN ?", userID, []string{ZTAPISettlementReserved, ZTAPISettlementPending}).
			Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrZTAPIAccountHasActiveSettlements
		}
		if hard {
			if err := tx.Model(&ZTAPIRequestSettlement{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return ErrZTAPIAccountHasFinancialHistory
			}
		}
	}
	if tx.Migrator().HasTable(&USDTTopUpOrder{}) {
		if err := tx.Model(&USDTTopUpOrder{}).
			Where("user_id = ? AND status IN ?", userID, []string{USDTTopUpStatusPending, USDTTopUpStatusConfirming}).
			Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrZTAPIAccountHasActiveTopUps
		}
		if hard {
			if err := tx.Model(&USDTTopUpOrder{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return ErrZTAPIAccountHasFinancialHistory
			}
		}
	}
	if tx.Migrator().HasTable(&CNYTopUpOrder{}) {
		if err := tx.Model(&CNYTopUpOrder{}).
			Where("user_id = ? AND state IN ?", userID, []string{CNYTopUpPending, CNYTopUpRefundHold}).
			Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrZTAPIAccountHasActiveTopUps
		}
	}
	if tx.Migrator().HasTable(&TopUp{}) {
		if err := tx.Model(&TopUp{}).
			Where("user_id = ? AND status = ?", userID, common.TopUpStatusPending).
			Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrZTAPIAccountHasActiveTopUps
		}
	}
	if !hard {
		return nil
	}
	if tx.Migrator().HasTable(&BalanceLedger{}) {
		if err := tx.Model(&BalanceLedger{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrZTAPIAccountHasFinancialHistory
		}
	}
	if tx.Migrator().HasTable(&TopUp{}) {
		if err := tx.Model(&TopUp{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrZTAPIAccountHasFinancialHistory
		}
	}
	if tx.Migrator().HasTable(&CNYTopUpOrder{}) {
		if err := tx.Model(&CNYTopUpOrder{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrZTAPIAccountHasFinancialHistory
		}
	}
	return nil
}

// An account close cannot erase the identity needed to settle earned cash or
// a historical referral promise on either side. No API balance, token or channel is changed.
func deleteZTAPIUserWithReferralGuard(userID int, hard bool) (bool, error) {
	if DB == nil {
		return true, ErrZTAPIReferralNotReady
	}
	hasReferral := DB.Migrator().HasTable(&ZTAPIReferralCampaign{}) || DB.Migrator().HasTable(&ZTAPIReferralLedgerEntry{}) || DB.Migrator().HasTable(&ZTAPIReferralBinding{})
	hasFinance := DB.Migrator().HasTable(&BalanceLedger{}) || DB.Migrator().HasTable(&ZTAPIRequestSettlement{}) || DB.Migrator().HasTable(&USDTTopUpOrder{}) || DB.Migrator().HasTable(&TopUp{}) || DB.Migrator().HasTable(&CNYTopUpOrder{})
	if !hasReferral && !hasFinance {
		return false, nil
	}
	if !hasReferral {
		if DB.Dialector.Name() == "sqlite" {
			balanceLedgerSQLiteMu.Lock()
			defer balanceLedgerSQLiteMu.Unlock()
		}
		err := DB.Transaction(func(tx *gorm.DB) error {
			if err := checkZTAPIUserFinancialDeletionGuards(tx, userID, hard); err != nil {
				return err
			}
			query := tx.Where("id = ?", userID)
			if hard {
				query = query.Unscoped()
			}
			return query.Delete(&User{}).Error
		})
		return true, err
	}
	err := referralTransaction(context.Background(), func(tx *gorm.DB) error {
		if err := referralLockAccount(tx, userID); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&ZTAPIReferralLedgerEntry{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrZTAPIReferralAccountClosureNeedsReview
		}
		if err := tx.Model(&ZTAPIReferralWithdrawal{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrZTAPIReferralAccountClosureNeedsReview
		}
		// Evidence discovery and refunds can arrive after a binding expires.
		// Neither expiry nor a scan cursor proves that all historical obligations
		// are settled; retain both identities for manual account-closure review.
		if err := tx.Model(&ZTAPIReferralBinding{}).Where("inviter_id = ? OR user_id = ?", userID, userID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrZTAPIReferralAccountClosureNeedsReview
		}
		if err := checkZTAPIUserFinancialDeletionGuards(tx, userID, hard); err != nil {
			return err
		}
		query := tx.Where("id = ?", userID)
		if hard {
			query = query.Unscoped()
		}
		return query.Delete(&User{}).Error
	})
	return true, err
}
