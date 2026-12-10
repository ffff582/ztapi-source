package controller

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var (
	errAdminLogAccountSelector = errors.New("invalid exact account selector")
	errAdminLogAccountLookup   = errors.New("admin log account lookup failed")
	adminSupplierDebitPattern  = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?$`)
)

func adminLogExactAccountHeader(c *gin.Context) (string, error) {
	plain := c.Request.Header.Values("X-ZTAPI-Log-User")
	encoded := c.Request.Header.Values("X-ZTAPI-Log-User-B64")
	switch len(plain) + len(encoded) {
	case 0:
		return "", nil
	case 1:
	default:
		return "", errAdminLogAccountSelector
	}
	var selector string
	if len(encoded) == 1 {
		// Browser headers are byte strings. Encode UTF-8 without moving PII to the URL.
		if len(encoded[0]) > base64.RawURLEncoding.EncodedLen(128) {
			return "", errAdminLogAccountSelector
		}
		decoded, err := base64.RawURLEncoding.Strict().DecodeString(encoded[0])
		if err != nil {
			return "", errAdminLogAccountSelector
		}
		selector = string(decoded)
	} else {
		selector = plain[0]
	}
	if len(selector) > 128 || !utf8.ValidString(selector) || strings.ContainsAny(selector, "\r\n\x00") {
		return "", errAdminLogAccountSelector
	}
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return "", errAdminLogAccountSelector
	}
	return selector, nil
}

func resolveAdminRequestLogAccount(c *gin.Context, exact string) ([]int, error) {
	ids := make([]int, 0)
	var candidates []struct {
		ID              int
		Username, Email string
	}
	// Only this lookup sees the selector. Prevent SQL diagnostics from printing it.
	err := model.DB.WithContext(c.Request.Context()).Session(&gorm.Session{Logger: logger.Discard}).
		Model(&model.User{}).Select("id", "username", "email").
		Where("(username = ? OR email = ?)", exact, exact).Limit(101).Find(&candidates).Error
	if err != nil || len(candidates) > 100 {
		return nil, errAdminLogAccountLookup
	}
	for _, user := range candidates {
		// MySQL can match case or padding variants through its collation.
		if user.Username == exact || user.Email == exact {
			ids = append(ids, user.ID)
		}
	}
	return ids, nil
}

type adminRequestProcurement struct {
	SupplierCostVerifiedU *string `json:"supplier_cost_verified_u"`
	GrossU                *string `json:"gross_u"`
}

type adminRequestAmounts struct {
	sold        *string
	procurement adminRequestProcurement
}

type adminSettledLogRequest struct {
	ID                          uint
	UserID, ChannelID           int
	RequestID                   string
	UpstreamRequestID           string
	ChargedQuota, RefundedQuota int64
}

func loadAdminRequestAmounts(ctx context.Context, rows []adminRequestLogRow, readProcurement bool) map[int]adminRequestAmounts {
	if model.DB == nil || !finitePositive(common.QuotaPerUnit) {
		return nil
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Type == model.LogTypeConsume && row.RequestID != "" && row.ChannelID > 0 {
			ids = append(ids, row.RequestID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var settled []adminSettledLogRequest
	db := model.DB.WithContext(ctx)
	// Only a single dispatched attempt can be projected as a whole request
	// without folding in independently charged retries or a pending review.
	if err := db.Table("ztapi_request_settlements AS s").
		Select("s.id, s.user_id, s.request_id, s.charged_quota, s.refunded_quota, a.channel_id, a.upstream_request_id").
		Joins("JOIN ztapi_request_attempts AS a ON a.settlement_id = s.id AND a.attempt = s.final_attempt").
		Where("s.request_id IN ? AND s.status = ? AND s.dispatched = ? AND s.final_attempt = 1", ids, model.ZTAPISettlementSettled, true).
		Where("NOT EXISTS (SELECT 1 FROM ztapi_request_attempts AS extra WHERE extra.settlement_id = s.id AND extra.id <> a.id)").Scan(&settled).Error; err != nil {
		return nil
	}
	byRequest := make(map[string]adminSettledLogRequest, len(settled))
	for _, request := range settled {
		byRequest[request.RequestID] = request
	}
	verified := map[uint]decimal.Decimal(nil)
	if readProcurement {
		verified = adminVerifiedSupplierDebits(db, settled)
	}
	unit := decimal.NewFromFloat(common.QuotaPerUnit)
	amounts := make(map[int]adminRequestAmounts, len(rows))
	for _, row := range rows {
		s, ok := byRequest[row.RequestID]
		if !ok || row.Type != model.LogTypeConsume || row.ChannelID != s.ChannelID || row.UserID != s.UserID ||
			(row.UpstreamRequestID != "" && row.UpstreamRequestID != s.UpstreamRequestID) ||
			s.ChargedQuota < 0 || s.RefundedQuota < 0 || s.RefundedQuota > s.ChargedQuota {
			continue
		}
		sold := decimal.NewFromInt(s.ChargedQuota - s.RefundedQuota).Div(unit)
		soldText := sold.String()
		item := adminRequestAmounts{sold: &soldText}
		if cost, ok := verified[s.ID]; ok && s.RefundedQuota == 0 {
			costText, grossText := cost.String(), sold.Sub(cost).String()
			item.procurement = adminRequestProcurement{SupplierCostVerifiedU: &costText, GrossU: &grossText}
		}
		amounts[row.ID] = item
	}
	return amounts
}

func adminVerifiedSupplierDebits(db *gorm.DB, settled []adminSettledLogRequest) map[uint]decimal.Decimal {
	ids := make([]uint, 0, len(settled))
	for _, request := range settled {
		if request.RefundedQuota == 0 {
			ids = append(ids, request.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var receipts []struct {
		SettlementID                                                                    uint
		SupplierRecordID, PayloadHash, RecordJSON, CredentialVersion, UpstreamRequestID string
	}
	// Only an applied import linked to the original customer charge is enough
	// here. Reversals, duplicate claims and partial evidence stay unknown.
	if err := db.Table("ztapi_supplier_reconciliation_entries AS e").
		Select("e.settlement_id, e.supplier_record_id, e.payload_hash, e.record_json, c.credential_version, c.upstream_request_id").
		Joins("JOIN ztapi_supplier_reconciliation_batches AS b ON b.id = e.batch_id").
		Joins("JOIN ztapi_supplier_reconciliation_actions AS a ON a.entry_id = e.id AND a.kind = e.action_kind").
		Joins("JOIN ztapi_supplier_refund_charges AS c ON c.id = e.charge_id AND c.settlement_id = e.settlement_id AND c.user_id = e.user_id AND c.attempt = e.attempt AND c.channel_id = e.channel_id").
		Joins("JOIN ztapi_request_settlements AS s ON s.id = c.settlement_id AND s.user_id = c.user_id AND s.request_id = c.request_id AND s.charged_quota = c.charged_quota").
		Joins("JOIN ztapi_request_attempts AS rt ON rt.settlement_id = c.settlement_id AND rt.attempt = c.attempt AND rt.channel_id = c.channel_id AND rt.credential_version = c.credential_version AND rt.upstream_request_id = c.upstream_request_id").
		Where("e.settlement_id IN ? AND e.attempt = 1 AND e.match_reason = ? AND e.action_kind = ? AND b.status = ? AND a.status = ? AND c.billing_proof_id = 0 AND c.refunded_quota = 0 AND s.refunded_quota = 0",
			ids, "matched", model.ZTAPISupplierReconciliationActionExistingCharge, model.ZTAPISupplierReconciliationApplied, "linked").
		Where("NOT EXISTS (SELECT 1 FROM ztapi_supplier_reconciliation_entries AS other WHERE other.id <> e.id AND other.settlement_id = e.settlement_id)").
		Where("NOT EXISTS (SELECT 1 FROM ztapi_supplier_reconciliation_entries AS reversal WHERE reversal.original_record_id = e.supplier_record_id AND reversal.supplier = e.supplier)").
		Scan(&receipts).Error; err != nil {
		return nil
	}
	verified := make(map[uint]decimal.Decimal, len(receipts))
	for _, receipt := range receipts {
		digest := sha256.Sum256([]byte(receipt.RecordJSON))
		var record model.ZTAPISupplierLedgerRecord
		if receipt.PayloadHash != hex.EncodeToString(digest[:]) || common.UnmarshalJsonStr(receipt.RecordJSON, &record) != nil ||
			record.Currency != "USDT" || record.Billable == nil || !*record.Billable || record.OriginalRecordID != "" ||
			record.SupplierRecordID != receipt.SupplierRecordID || record.CredentialRef != receipt.CredentialVersion ||
			record.RequestID == "" || record.RequestID != receipt.UpstreamRequestID ||
			len(record.DebitAmount) > 64 || !adminSupplierDebitPattern.MatchString(record.DebitAmount) {
			continue
		}
		if debit, err := decimal.NewFromString(record.DebitAmount); err == nil && debit.IsPositive() {
			verified[receipt.SettlementID] = debit
		}
	}
	return verified
}
