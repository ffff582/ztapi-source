package model

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ZTAPIAutoUpstreamErrorSource = "auto_reconcile_confirmed_upstream_error"
	ztapiPendingQuietWindow      = 15 * time.Minute
	ztapiPendingXcloudWindow     = 25 * time.Minute
)

type ZTAPIPendingTriage struct {
	Tier                 string
	Reason               string
	CanRelease           bool
	NotBefore            time.Time
	Attempts             []ZTAPIRequestAttempt
	Evidence             *types.ZTAPIMeteringEvidence
	Xcloud               bool
	BillCount            int64
	CashMicroU           int64
	WireID               string
	XcloudSampleVerified bool
	XcloudSource         string
	XcloudVerifiedBillID string
}

// Internal only: populated by the authenticated Xcloud statement reader.
type ZTAPIXcloudZeroReceipt struct {
	LogID     int64
	WireID    string
	Source    string
	Group     string
	CreatedAt int64
}

func ztapiPendingXcloudChannel(channel int) bool {
	switch channel {
	case 4, 5, 6, 7, 8:
		return true
	}
	return false
}

func ztapiPendingMetering(usage string) *types.ZTAPIMeteringEvidence {
	var v struct {
		Evidence *types.ZTAPIMeteringEvidence `json:"ztapi_metering_evidence"`
	}
	if len(usage) > 65535 || common.RejectDuplicateJsonObjectMembers(strings.NewReader(usage)) != nil ||
		common.UnmarshalJsonStr(usage, &v) != nil || v.Evidence == nil || v.Evidence.Version != 1 {
		return nil
	}
	return v.Evidence
}

func ztapiPendingCompleted(e *types.ZTAPIMeteringEvidence) bool {
	return e != nil && e.DownstreamWriteState != "disconnected" && (e.DownstreamWriteState == "complete" ||
		e.UpstreamTerminal == "completed" || e.UpstreamTerminal == "response.completed")
}

func ztapiPendingObservedNoDelivery(e *types.ZTAPIMeteringEvidence, a ZTAPIRequestAttempt) bool {
	if e == nil || e.DownstreamBytesWritten == nil || *e.DownstreamBytesWritten != 0 || e.DownstreamWriteState == "disconnected" ||
		ztapiPendingCompleted(e) || e.UnverifiedUsage != nil || e.RawUsageOmitted || len(e.RawUsage) > 0 ||
		e.UsageObservations != 0 || len(e.UsageIntegrityReasons) != 0 || e.UsageSource == "upstream_reported" || a.SafetyOutcome {
		return false
	}
	switch a.HTTPStatus {
	case http.StatusRequestTimeout, 500, 502, 503, 504, 524:
		return true
	case 0:
		return a.UpstreamRequestID == ""
	}
	return (e.UpstreamTerminal == "response.failed" || e.UpstreamTerminal == "error") &&
		(e.DownstreamWriteState == "not_completed" || e.DownstreamWriteState == "failed")
}

// xcloudPendingExposure reads current collector evidence. In a mutation it
// locks in the collector's route -> sample order, after the parent row lock.
func xcloudPendingExposure(tx *gorm.DB, row ZTAPIRequestSettlement, attempts []ZTAPIRequestAttempt, lock bool, t *ZTAPIPendingTriage) error {
	for _, a := range attempts {
		t.Xcloud = t.Xcloud || ztapiPendingXcloudChannel(a.ChannelID)
	}
	if !tx.Migrator().HasTable(&xcloudSampleRequest{}) {
		if t.Xcloud || os.Getenv("ZTAPI_ENV") == "production" {
			return ErrZTAPISettlementConflict
		}
		return nil
	}
	var sample xcloudSampleRequest
	err := tx.Take(&sample, row.ID).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil {
		t.Xcloud = true
		if lock {
			if _, err = lockSampleRoute(tx, sample.SourceModel, sample.ChannelID); err != nil {
				return err
			}
			if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&sample, row.ID).Error; err != nil {
				return err
			}
		}
		t.WireID, t.CashMicroU, t.BillCount = sample.WireID, sample.CashMicroU, sample.BillCount
		t.XcloudSource = sample.SourceModel
		if len(attempts) == 1 {
			a := attempts[0]
			t.XcloudSampleVerified = sample.ChannelID == a.ChannelID && sample.CredentialSHA256 == a.CredentialVersion &&
				sample.SourceModel == sampleSourceForPublicModel(row.PublicModel) && sample.Status == "pending" &&
				sample.NetQuota == 0 && sample.BookedNetQuota == 0 && t.WireID != "" && t.WireID == a.UpstreamRequestID
		}
	}
	if !t.Xcloud {
		return nil
	}
	q := tx.Where("settlement_id = ?", row.ID)
	for _, a := range attempts {
		if a.UpstreamRequestID != "" {
			q = q.Or("credential_sha256 = ? AND upstream_request_id = ?", a.CredentialVersion, a.UpstreamRequestID)
		}
	}
	if t.WireID != "" {
		q = q.Or("credential_sha256 = ? AND upstream_request_id = ?", sample.CredentialSHA256, t.WireID)
	}
	var bills []xcloudSampleBill
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err = q.Limit(2).Find(&bills).Error; err != nil {
		return err
	}
	if len(bills) > 0 {
		t.BillCount = max(t.BillCount, int64(len(bills)))
	}
	for _, b := range bills {
		t.CashMicroU = max(t.CashMicroU, b.CashMicroU)
	}
	if t.XcloudSampleVerified && len(bills) == 1 && sample.BillCount == 1 && sample.CashMicroU > 0 {
		b := bills[0]
		group, known := ZTAPIXcloudChannelGroup20261128(sample.ChannelID)
		if known && b.SettlementID == row.ID && b.UpstreamRequestID == sample.WireID && b.CredentialSHA256 == sample.CredentialSHA256 &&
			b.SourceModel == sample.SourceModel && b.Group == group && b.CashMicroU == sample.CashMicroU && b.BillID != "" {
			t.XcloudVerifiedBillID = b.BillID
		}
	}
	return nil
}

func InspectZTAPIPendingTriage(tx *gorm.DB, row ZTAPIRequestSettlement, now time.Time) (ZTAPIPendingTriage, error) {
	return inspectZTAPIPendingTriage(tx, row, now, false)
}

func inspectZTAPIPendingTriage(tx *gorm.DB, row ZTAPIRequestSettlement, now time.Time, lock bool) (ZTAPIPendingTriage, error) {
	t := ZTAPIPendingTriage{Tier: "C", Reason: "evidence_missing", Evidence: ztapiPendingMetering(row.UsageJSON)}
	if row.Status != ZTAPISettlementPending || row.ID == 0 {
		return t, ErrZTAPISettlementPending
	}
	if err := tx.Where("settlement_id = ?", row.ID).Order("attempt").Limit(3).Find(&t.Attempts).Error; err != nil {
		return t, err
	}
	if err := xcloudPendingExposure(tx, row, t.Attempts, lock, &t); err != nil {
		return t, err
	}
	if t.BillCount != 0 || t.CashMicroU != 0 {
		t.Reason = "xcloud_bill_present"
	}
	var intentExists bool
	var intentErr error
	if lock {
		intentExists, intentErr = HasZTAPISettlementFinalizationIntentTx(tx, row.RequestID)
	} else {
		var intents []ZTAPISettlementFinalizationIntent
		intentErr = tx.Select("operation_id").Where("request_id = ?", row.RequestID).Limit(1).Find(&intents).Error
		intentExists = len(intents) > 0
	}
	if intentErr != nil {
		return t, intentErr
	} else if intentExists {
		t.Reason = "finalization_intent"
		return t, nil
	}
	if len(t.Attempts) == 0 || !row.Dispatched {
		return t, nil
	}
	if len(t.Attempts) != 1 {
		t.Reason = "multiple_attempts"
		return t, nil
	}
	a := t.Attempts[0]
	if t.Evidence != nil && t.Evidence.DownstreamWriteState == "disconnected" {
		t.Reason = "client_disconnected"
		return t, nil
	}
	if t.Evidence != nil && t.Evidence.UnverifiedUsage != nil && ztapiPendingCompleted(t.Evidence) && a.HTTPStatus == 200 && a.UpstreamRequestID != "" && (!t.Xcloud || t.XcloudVerifiedBillID != "") {
		t.Tier, t.Reason = "B", "observed_usage"
		return t, nil
	}
	if t.BillCount != 0 || t.CashMicroU != 0 || !ztapiPendingObservedNoDelivery(t.Evidence, a) {
		return t, nil
	}
	if row.CreatedAt.IsZero() {
		return t, nil
	}
	quiet := ztapiPendingQuietWindow
	if t.Xcloud {
		quiet = ztapiPendingXcloudWindow
	}
	latest := row.CreatedAt
	if a.UpdatedAt.After(latest) {
		latest = a.UpdatedAt
	}
	t.NotBefore = latest.Add(quiet)
	if t.Xcloud && !now.Before(t.NotBefore) {
		t.Reason = "xcloud_zero_charge_unverified"
		return t, nil
	}
	t.Tier, t.Reason = "A", "zero_delivery"
	t.CanRelease = !t.Xcloud && !now.Before(t.NotBefore)
	return t, nil
}

func ReleaseZTAPITriagedPending(id uint, operator int, now time.Time) (*ZTAPIRequestSettlement, error) {
	if id == 0 || operator < 0 {
		return nil, ErrZTAPISettlementInvalid
	}
	var row ZTAPIRequestSettlement
	if err := DB.Take(&row, id).Error; err != nil {
		return nil, err
	}
	t, err := InspectZTAPIPendingTriage(DB, row, now)
	if err != nil {
		return nil, err
	}
	if !t.CanRelease || len(t.Attempts) != 1 {
		return nil, ErrZTAPISettlementConflict
	}
	a := t.Attempts[0]
	ref := fmt.Sprintf("local:zero-downstream-bytes:settlement:%d:attempt:%d", id, a.Attempt)
	proof := ZTAPINoChargeProof{Source: ZTAPIAutoUpstreamErrorSource, ProofID: ref, VerificationReference: ref,
		Attempts: []ZTAPINoChargeAttempt{{Attempt: a.Attempt, ChannelID: a.ChannelID, CredentialVersion: a.CredentialVersion, UpstreamRequestID: a.UpstreamRequestID, VerificationReference: ref}}}
	return resolveZTAPIPendingNoChargeAt(id, operator, proof, operator > 0, now, nil)
}

func ReleaseZTAPITriagedXcloudPending(id uint, now time.Time, receipt ZTAPIXcloudZeroReceipt) (*ZTAPIRequestSettlement, error) {
	var row ZTAPIRequestSettlement
	if err := DB.Take(&row, id).Error; err != nil {
		return nil, err
	}
	t, err := InspectZTAPIPendingTriage(DB, row, now)
	if err != nil {
		return nil, err
	}
	if !t.XcloudSampleVerified || len(t.Attempts) != 1 || t.Reason != "xcloud_zero_charge_unverified" {
		return nil, ErrZTAPISettlementConflict
	}
	a := t.Attempts[0]
	ref := fmt.Sprintf("xcloud:/api/log/token:id=%d:type=5:quota=0", receipt.LogID)
	proof := ZTAPINoChargeProof{Source: ZTAPIAutoUpstreamErrorSource, ProofID: fmt.Sprintf("sample:%d:%d", id, receipt.LogID), VerificationReference: ref,
		Attempts: []ZTAPINoChargeAttempt{{Attempt: a.Attempt, ChannelID: a.ChannelID, CredentialVersion: a.CredentialVersion, UpstreamRequestID: a.UpstreamRequestID, VerificationReference: ref}}}
	return resolveZTAPIPendingNoChargeAt(id, 0, proof, false, now, &receipt)
}

func validateZTAPIXcloudZeroReceipt(tx *gorm.DB, row ZTAPIRequestSettlement, t ZTAPIPendingTriage, r ZTAPIXcloudZeroReceipt, now time.Time) (*xcloudSampleRequest, error) {
	if !t.XcloudSampleVerified || t.BillCount != 0 || t.CashMicroU != 0 || len(t.Attempts) != 1 || t.Reason != "xcloud_zero_charge_unverified" ||
		r.LogID <= 0 || r.WireID != t.WireID || r.Source != t.XcloudSource || r.CreatedAt < row.CreatedAt.Add(-3*time.Second).Unix() || r.CreatedAt > t.Attempts[0].UpdatedAt.Add(2*time.Minute).Unix() {
		return nil, ErrZTAPISettlementConflict
	}
	a := t.Attempts[0]
	group, known := ZTAPIXcloudChannelGroup20261128(a.ChannelID)
	if !known || r.Group != group {
		return nil, ErrZTAPISettlementConflict
	}
	route, err := lockSampleRoute(tx, t.XcloudSource, a.ChannelID)
	if err != nil {
		return nil, err
	}
	if route.CredentialSHA256 != a.CredentialVersion || route.PausedSettlementID != 0 || route.ObservedAt < t.NotBefore.Unix() ||
		route.ObservedAt < now.Add(-sampleWatchFreshness).Unix() || route.ObservedAt > now.Add(time.Minute).Unix() {
		return nil, ErrZTAPISettlementConflict
	}
	var sample xcloudSampleRequest
	if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&sample, row.ID).Error; err != nil {
		return nil, err
	}
	if err = claimXcloudSampleWire(tx, sample, r.WireID); err != nil {
		return nil, err
	}
	return &sample, nil
}
