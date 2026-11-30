package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// ApplyZTAPIXcloudPublicationWithSamples20261130 selects the R54 sample basis,
// not a verified cost bound. The protected install/lock contract still applies.
func ApplyZTAPIXcloudPublicationWithSamples20261130(ctx context.Context, operator int, req ZTAPIXcloudPublish20261128, install func(current, transition ZTAPIReferralCostAttestation) error) (*ZTAPIModelPublicationSnapshot, error) {
	return applyXcloudPublicationWithCost(ctx, operator, req, nil, install, true)
}

// ReviewZTAPIXcloudSampleAdmission20261130 reads the selected platform verification
// and an independent supplier sample. It is advisory: no evidence is installed,
// no watcher is started and the publication transaction repeats the review.
func ReviewZTAPIXcloudSampleAdmission20261130(db *gorm.DB, req ZTAPIXcloudPublish20261128) (*ZTAPIXcloudSampleAdmission, error) {
	if db == nil || req.ConfigID <= 0 || req.SourceID <= 0 || req.VerificationID <= 0 || req.Version == 0 || req.SnapshotID != 0 {
		return nil, errors.New("R54 sample admission requires an exact unpublished candidate and selected verification")
	}
	var c ZTAPIModelConfig
	if err := db.First(&c, req.ConfigID).Error; err != nil {
		return nil, err
	}
	scope, ok := r54CandidateScopes[c.SourceModel]
	if !ok || c.ID != scope.config || c.Published || c.PublicationSnapshotID != 0 || c.Version != req.Version || !slices.Equal(c.Groups(), []string{"default"}) {
		return nil, errors.New("not the authorized unpublished R54 config, version or group")
	}
	var s ZTAPIModelPriceSource
	if err := db.Where("model_config_id = ?", c.ID).Order("version DESC, id DESC").First(&s).Error; err != nil {
		return nil, err
	}
	if s.ID != req.SourceID || s.SourceModel != c.SourceModel || s.CreatedAt <= 0 {
		return nil, ErrZTAPIModelVersionConflict
	}
	var v ZTAPIModelVerification
	if err := db.First(&v, req.VerificationID).Error; err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if !ztapiXcloudCohortVerified(v, c, scope.channel) || v.VerifiedAt < s.CreatedAt || v.VerifiedAt > now.Unix() || v.VerifiedAt < now.Add(-ztapiPublicationEvidenceMaxAge).Unix() {
		return nil, errors.New("selected R54 platform verification is stale, incomplete or for another route")
	}
	report, err := evaluateXcloudSamplePricing(&s, scope.channel)
	if err != nil {
		return nil, err
	}
	if err := XcloudSampleRouteReady(db, c.SourceModel, scope.channel); err != nil {
		return nil, err
	}
	report.VerificationID = v.ID
	return &report, nil
}

func (r *ZTAPIXcloudSampleAdmission) record(tx *gorm.DB, snap ZTAPIModelPublicationSnapshot, operator int) error {
	if snap.SourceModel != r.SourceModel || snap.PriceSourceID != r.SourceID || !slices.Equal(snap.ChannelIDs(), []int{r.ChannelID}) {
		return errors.New("sample admission does not match the prospective snapshot")
	}
	raw, err := common.Marshal(r)
	if err != nil {
		return err
	}
	return tx.Create(&ZTAPIAuditEvent{Action: "model.xcloud_r54_sample_review", ModelConfigID: snap.ModelConfigID, PublicName: snap.PublicName,
		Version: snap.ModelVersion, OperatorID: operator, CreatedAt: common.GetTimestamp(), Payload: string(raw)}).Error
}

// This report distinguishes modeled customer face value from archived supplier
// debits. Neither the quote nor these observations establish a future cost cap.
type ZTAPIXcloudSampleOrder struct {
	ReceiptSHA256      string `json:"receipt_sha256"`
	ObservedCashMicroU int64  `json:"observed_supplier_cash_micro_u"`
	CandidateQuota     int64  `json:"modeled_station_quota"`
}

type ZTAPIXcloudSampleAdmission struct {
	Basis          string                           `json:"basis"`
	SourceModel    string                           `json:"source_model"`
	ChannelID      int                              `json:"channel_id"`
	Group          string                           `json:"supplier_group"`
	Tier           string                           `json:"quote_tier"`
	SourceID       int64                            `json:"price_source_id"`
	VerificationID int64                            `json:"platform_verification_id"`
	QuoteSHA256    string                           `json:"quote_sha256"`
	ArchiveSHA256  string                           `json:"reviewed_cost_archive_sha256"`
	Rates          map[string]ZTAPIXcloudSampleRate `json:"dated_quote_and_retail_per_million"`
	ExtraFeeBasis  string                           `json:"extra_order_fee_basis"`
	Orders         []ZTAPIXcloudSampleOrder         `json:"orders"`
}

type ZTAPIXcloudSampleRate struct {
	QuotedCash   string `json:"quoted_supplier_cash"`
	FrozenRetail string `json:"frozen_retail"`
}

func evaluateXcloudSamplePricing(source *ZTAPIModelPriceSource, channel int) (ZTAPIXcloudSampleAdmission, error) {
	var empty ZTAPIXcloudSampleAdmission
	if source == nil || source.ID <= 0 || source.PricePolicy != string(ZTAPIPricePolicyTokenQuotaGuardV1) || common.QuotaPerUnit != 500000 {
		return empty, errors.New("R54 sample pricing requires the persisted token quota guard successor and original quota scale")
	}
	report, err := expectedXcloudSamplePricing(source.SourceModel, channel)
	if err != nil {
		return empty, err
	}
	sale, err := ztapiXcloudRules20261128(source)
	if err != nil {
		return empty, err
	}
	if source.SpendTier != report.Group || source.SourceDocumentChecksum != report.QuoteSHA256 || len(sale) != len(report.Rates) {
		return empty, errors.New("R54 staged group, dated quote or dimensions differ")
	}
	for dim, rate := range report.Rates {
		retail, ok := sale[dim]
		if !ok || !ztapiSameDecimal(retail.String(), rate.FrozenRetail) {
			return empty, fmt.Errorf("R54 staged tariff differs for %s/%s", source.SourceModel, dim)
		}
	}
	report.SourceID = source.ID
	return report, nil
}

// Independent of the selected verification, database IDs and live monitor state.
func expectedXcloudSamplePricing(name string, ch int) (ZTAPIXcloudSampleAdmission, error) {
	var empty ZTAPIXcloudSampleAdmission
	scope, ok := r54CandidateScopes[name]
	if !ok || scope.channel != ch {
		return empty, errors.New("outside R54 sample admission scope")
	}
	price, err := BuildZTAPIXcloudR54CandidatePrice(name, ch, scope.group, nil)
	if err != nil {
		return empty, err
	}
	report := ZTAPIXcloudSampleAdmission{Basis: "r54_sample_pricing", SourceModel: name, ChannelID: ch, Group: scope.group, Tier: price.tier,
		QuoteSHA256: ZTAPIXcloudQuoteSHA25620261128, ArchiveSHA256: xcloudSampleR54ArchiveSHA, ExtraFeeBasis: "not_verified_by_samples", Rates: make(map[string]ZTAPIXcloudSampleRate, len(price.cash))}
	for dim, cash := range price.cash {
		retail := price.sale[dim]
		if !cash.IsPositive() || retail.Mul(decimal.NewFromInt(11)).LessThan(cash.Mul(decimal.NewFromInt(14))) {
			return empty, fmt.Errorf("R54 dated quote misses the 10 percent stress floor for %s/%s", name, dim)
		}
		report.Rates[dim] = ZTAPIXcloudSampleRate{cash.String(), retail.String()}
	}
	bills := xcloudSampleR54Bills[name]
	if len(bills) == 0 {
		return empty, errors.New("no R54 receipts for the exact source")
	}
	short := ZTAPIBillingDimensionCacheWrite5m
	if _, ok := price.cash[ZTAPIBillingDimensionCacheWrite]; ok {
		short = ZTAPIBillingDimensionCacheWrite
	}
	for _, b := range bills {
		q, err := price.Quote(map[string]int64{ZTAPIBillingDimensionInputTokens: b.input, ZTAPIBillingDimensionOutputTokens: b.output, ZTAPIBillingDimensionCacheRead: b.read,
			short: b.shortWrite, ZTAPIBillingDimensionCacheWrite1h: b.longWrite})
		if err != nil {
			return empty, err
		}
		minimum, err := r54StressMinimum(b.cash)
		if err != nil || b.cash <= 0 || q.ModeledCashMicros != b.cash || q.CandidateQuota < minimum {
			return empty, fmt.Errorf("R54 receipt %s differs from the quote or misses its per-order 10 percent stress floor", b.receipt)
		}
		report.Orders = append(report.Orders, ZTAPIXcloudSampleOrder{b.receipt, b.cash, q.CandidateQuota})
	}
	return report, nil
}
