package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ztapiYunxinImageProbeSHA20261211 = "7b1de80bfe06d8119df462f12f1f2e678ab7885db1c84f9c015fdbac2e391ca2"

var ztapiYunxinImageOrder20261211 = []string{"gpt-image-2", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst"}

type ztapiYunxinImageProbe20261211 struct {
	ID        int             `json:"config_id"`
	Model     string          `json:"model"`
	Tag       string          `json:"probe_tag"`
	RequestID string          `json:"request_id"`
	At        time.Time       `json:"dispatched_at_utc"`
	Latency   int64           `json:"elapsed_ms"`
	HTTP      int             `json:"http"`
	Usage     json.RawMessage `json:"usage"`
	Image     struct {
		Format               string `json:"format"`
		Width, Height, Bytes int
		SHA256               string `json:"sha256"`
	} `json:"image"`
	Before string `json:"before_points"`
	After  string `json:"after_points"`
	Delta  string `json:"delta_points"`
}

func verifyZTAPIYunxinImageEvidence20261211(raw []byte, now time.Time) (map[string]ztapiYunxinImageProbe20261211, error) {
	var report struct {
		Status   string `json:"status"`
		Supplier struct {
			AppID         int    `json:"app_id"`
			TokenID       int    `json:"test_token_id"`
			DirectoryHTTP int    `json:"directory_http"`
			Start         int64  `json:"meter_period_start"`
			End           int64  `json:"meter_period_end"`
			Before        string `json:"baseline_points"`
			After         string `json:"final_meter_points"`
			Total         string `json:"total_incremental_points"`
		} `json:"supplier"`
		Probes []ztapiYunxinImageProbe20261211 `json:"probes"`
	}
	if len(raw) == 0 || len(raw) > 512<<10 || fmt.Sprintf("%x", sha256.Sum256(raw)) != ztapiYunxinImageProbeSHA20261211 ||
		common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil || common.Unmarshal(raw, &report) != nil || report.Status != "completed" ||
		report.Supplier.AppID != 30586159 || report.Supplier.TokenID != 1466 || report.Supplier.DirectoryHTTP != 200 ||
		report.Supplier.Start <= 0 || report.Supplier.End <= report.Supplier.Start || len(report.Probes) != 4 {
		return nil, errors.New("yunxin_image_evidence_identity_failed")
	}
	byModel := make(map[string]ztapiYunxinImageProbe20261211, 3)
	last, running := report.Supplier.Before, decimal.Zero
	var previous time.Time
	ids := make(map[string]bool, 4)
	for index, probe := range report.Probes {
		source := ztapiYunxinImageOrder20261211[index%3]
		identity := ztapiYunxinImageIdentities20261211[source]
		expectedTag := "long113w"
		if index == 3 {
			expectedTag = "short8w_contrast"
		}
		usage, err := types.ParseZTAPIGPTImage2NativeUsage(string(probe.Usage))
		if err != nil || usage["image_input"] != 0 || usage["text_input"] <= 0 || usage["image_output"] <= 0 ||
			probe.HTTP != 200 || probe.ID != identity.id || probe.Model != types.ZTAPIYunxinImagePhysicalModel20261211(source) ||
			probe.Tag != expectedTag || !strings.HasPrefix(probe.RequestID, "req_") || ids[probe.RequestID] || probe.Latency <= 0 ||
			probe.At.UnixMilli() < report.Supplier.Start || probe.At.UnixMilli()+probe.Latency > report.Supplier.End ||
			probe.At.Before(now.Add(-ztapiPublicationEvidenceMaxAge)) || probe.At.After(now) || !probe.At.After(previous) ||
			probe.Image.Format != "png" || probe.Image.Width != 1254 || probe.Image.Height != 1254 || probe.Image.Bytes <= 0 || len(probe.Image.SHA256) != 64 ||
			probe.Before != last || !running.LessThan(decimal.NewFromInt(40)) {
			return nil, errors.New("yunxin_image_evidence_request_failed")
		}
		const pointsFactor = "268.32"
		quote := decimal.NewFromInt(5).Mul(decimal.NewFromInt(usage["text_input"])).Add(decimal.NewFromInt(30).Mul(decimal.NewFromInt(usage["image_output"]))).Shift(-6).Mul(decimal.RequireFromString(pointsFactor))
		before, errBefore := decimal.NewFromString(probe.Before)
		after, errAfter := decimal.NewFromString(probe.After)
		delta, errDelta := decimal.NewFromString(probe.Delta)
		if errBefore != nil || errAfter != nil || errDelta != nil || !delta.IsPositive() || !delta.Equal(quote) || !after.Sub(before).Equal(delta) {
			return nil, errors.New("yunxin_image_evidence_debit_mismatch")
		}
		running, previous, last, ids[probe.RequestID] = running.Add(delta), probe.At.Add(time.Duration(probe.Latency)*time.Millisecond), probe.After, true
		byModel[source] = probe
	}
	if last != report.Supplier.After || running.StringFixed(8) != report.Supplier.Total || running.GreaterThan(decimal.NewFromInt(60)) {
		return nil, errors.New("yunxin_image_evidence_budget_mismatch")
	}
	return byModel, nil
}

type ZTAPIYunxinImageLaunchResult20261211 struct {
	Before int                                      `json:"before"`
	After  int                                      `json:"after"`
	Models []ZTAPIYunxinRebalanceItemResult20261210 `json:"models"`
}

var errZTAPIYunxinImagePreview20261211 = errors.New("yunxin_image_preview_rollback")

func ApplyZTAPIYunxinImageLaunch20261211(ctx context.Context, operator int, raw []byte, preview bool, check func(*gorm.DB) error) (ZTAPIYunxinImageLaunchResult20261211, error) {
	var result ZTAPIYunxinImageLaunchResult20261211
	if DB == nil || ctx == nil || operator <= 0 || check == nil {
		return result, errors.New("yunxin_image_missing_transaction_authority")
	}
	now := time.Now().UTC()
	proof, err := verifyZTAPIYunxinImageEvidence20261211(raw, now)
	if err != nil {
		return result, err
	}
	return applyZTAPIYunxinImageTransaction20261211(ctx, operator, proof, now, preview, check)
}

func applyZTAPIYunxinImageTransaction20261211(ctx context.Context, operator int, proof map[string]ztapiYunxinImageProbe20261211, now time.Time, preview bool, check func(*gorm.DB) error) (ZTAPIYunxinImageLaunchResult20261211, error) {
	var result ZTAPIYunxinImageLaunchResult20261211
	err := withZTAPICatalogWrite(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		before, err := loadZTAPIActivePublications(tx)
		if err != nil || len(before) != 33 || len(buildZTAPIPublicCatalog(before)) != 33 {
			return errors.New("yunxin_image_baseline_not_thirty_three")
		}
		result.Before = len(before)
		if err := addZTAPIYunxinImageRoutes20261211(tx); err != nil {
			return err
		}
		for _, source := range ztapiYunxinImageOrder20261211 {
			added, err := publishZTAPIYunxinImage20261211(tx, source, proof[source], operator, now.Unix())
			if err != nil {
				return err
			}
			result.Models = append(result.Models, added)
		}
		after, err := loadZTAPIActivePublications(tx)
		if err != nil || len(after) != 36 || len(buildZTAPIPublicCatalog(after)) != 36 {
			return errors.New("yunxin_image_target_not_thirty_six")
		}
		result.After = len(after)
		byName := make(map[string]ZTAPIRuntimePublication, len(after))
		for _, item := range after {
			byName[item.PublicName] = item
		}
		for _, existing := range before {
			if !reflect.DeepEqual(existing, byName[existing.PublicName]) {
				return errors.New("yunxin_image_changed_unrelated_publication")
			}
		}
		quoted, err := loadZTAPIQuotedPublications(tx)
		if err != nil || !slices.ContainsFunc(quoted, func(row ZTAPIRuntimePublication) bool { return row.PublicName == "zt-gp-image-2" }) ||
			!slices.ContainsFunc(quoted, func(row ZTAPIRuntimePublication) bool { return row.PublicName == "zt-gpt-image-2.5-flare" }) ||
			!slices.ContainsFunc(quoted, func(row ZTAPIRuntimePublication) bool { return row.PublicName == "zt-gpt-image-2.5-sunburst" }) {
			return errors.New("yunxin_image_public_quote_gate_filtered_target")
		}
		if err := check(tx); err != nil {
			return err
		}
		if preview {
			return errZTAPIYunxinImagePreview20261211
		}
		return nil
	})
	if preview && errors.Is(err, errZTAPIYunxinImagePreview20261211) {
		return result, nil
	}
	if err == nil {
		invalidateZTAPICatalogCaches()
	}
	return result, err
}

func addZTAPIYunxinImageRoutes20261211(tx *gorm.DB) error {
	var ch Channel
	if err := tx.Omit("key", "ztapi_key_ciphertext").Clauses(clause.Locking{Strength: "UPDATE"}).First(&ch, 2).Error; err != nil {
		return err
	}
	if !ch.ZTAPIManaged || ch.Type != constant.ChannelTypeOpenAI || ch.Status != common.ChannelStatusEnabled || !slices.Contains(ch.GetGroups(), "default") ||
		!types.IsZTAPIYunxinImageRoute20261211(ch.Id, ch.GetBaseURL(), "gpt-image-2", "gpt-image-2-hc") {
		return errors.New("yunxin_image_live_route_identity_mismatch")
	}
	mapping := map[string]string{}
	if raw := strings.TrimSpace(ch.GetModelMapping()); raw != "" && (common.RejectDuplicateJsonObjectMembers(strings.NewReader(raw)) != nil || common.UnmarshalJsonStr(raw, &mapping) != nil || mapping == nil) {
		return errors.New("yunxin_image_existing_model_mapping_invalid")
	}
	models := ch.GetModels()
	for _, source := range ztapiYunxinImageOrder20261211 {
		physical := types.ZTAPIYunxinImagePhysicalModel20261211(source)
		if (mapping[source] != "" && mapping[source] != physical) || (mapping[physical] != "" && mapping[physical] != physical) {
			return errors.New("yunxin_image_conflicting_live_mapping")
		}
		mapping[source] = physical
		if !slices.Contains(models, source) {
			models = append(models, source)
		}
		ability := Ability{Group: "default", Model: source, ChannelId: ch.Id, Enabled: true, Priority: ch.Priority, Weight: uint(ch.GetWeight()), Tag: ch.Tag}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ability).Error; err != nil {
			return err
		}
		var effective Ability
		if err := tx.Where(&Ability{Group: "default", Model: source, ChannelId: 2}).Take(&effective).Error; err != nil || !effective.Enabled {
			return errors.New("yunxin_image_default_route_is_not_enabled")
		}
	}
	encoded, err := common.Marshal(mapping)
	if err != nil {
		return err
	}
	return tx.Model(&Channel{}).Where("id = ?", 2).Updates(map[string]any{"models": strings.Join(models, ","), "model_mapping": string(encoded)}).Error
}

func publishZTAPIYunxinImage20261211(tx *gorm.DB, source string, proof ztapiYunxinImageProbe20261211, operator int, now int64) (ZTAPIYunxinRebalanceItemResult20261210, error) {
	var result ZTAPIYunxinRebalanceItemResult20261210
	identity := ztapiYunxinImageIdentities20261211[source]
	var old ZTAPIModelConfig
	if err := tx.First(&old, identity.id).Error; err != nil {
		return result, err
	}
	if old.SourceModel != source || old.Published || (old.PublicName != nil && *old.PublicName != "" && *old.PublicName != identity.public) {
		return result, errors.New("yunxin_image_config_identity_mismatch")
	}
	if err := validateZTAPIPublicNameClaimTx(tx, old.ID, source, identity.public); err != nil {
		return result, err
	}
	next := old
	next.PublicName, next.Family, next.ProviderFamily, next.Protocol = &identity.public, ZTAPIModelFamilyOpenAI, ZTAPIProviderOpenAI, ZTAPIProtocolOpenAICompatible
	next.EnabledGroups = `["default"]`
	price, err := buildZTAPIYunxinImagePrice20261211(source, old.ID, operator)
	if err != nil {
		return result, err
	}
	preview, err := BuildZTAPIModelPricePreview(&price)
	if err != nil {
		return result, err
	}
	if err := applyZTAPICommercialPreview(&next, preview); err != nil {
		return result, err
	}
	var prior ZTAPIModelPriceSource
	lookup := tx.Where("model_config_id = ?", old.ID).Order("version DESC, id DESC").Limit(1).Find(&prior)
	if lookup.Error != nil {
		return result, lookup.Error
	}
	price.Version, price.CreatedAt = prior.Version+1, now
	if err := tx.Create(&price).Error; err != nil {
		return result, err
	}
	_, protocol, err := types.BuildZTAPIYunxinImageProtocol20261211(source)
	if err != nil {
		return result, err
	}
	usage, err := types.ParseZTAPIGPTImage2NativeUsage(string(proof.Usage))
	if err != nil {
		return result, err
	}
	v := ZTAPIModelVerification{Modality: ZTAPIModalityImage, ModelConfigID: old.ID, ChannelID: 2, Protocol: next.Protocol,
		NonStreamingPassed: true, UsageReconciled: true, MediaResultValid: true, StatusCategory: "verified",
		LatencyMilliseconds: proof.Latency, PromptTokens: int(usage["text_input"]), CompletionTokens: int(usage["image_output"]),
		TotalTokens: int(usage["text_input"] + usage["image_output"]), ImageProtocolContractJSON: protocol,
		OperatorID: operator, VerifiedAt: proof.At.Unix()}
	if err := tx.Create(&v).Error; err != nil {
		return result, err
	}
	// Do not inherit old retail metering. This inserts a new immutable authority;
	// the prior #85 snapshots and every in-flight reservation remain intact.
	s := ZTAPIModelPublicationSnapshot{ModelConfigID: old.ID, ModelVersion: old.Version + 1, SourceModel: source, PublicName: identity.public,
		Protocol: next.Protocol, ProviderFamily: next.ProviderFamily, EnabledGroups: next.EnabledGroups, AllowedChannelIDs: `[2]`,
		PriceSourceID: price.ID, VerificationIDs: fmt.Sprintf("[%d]", v.ID), ImageProtocolContractJSON: protocol,
		InputPricePerMillion: next.InputPricePerMillion, OutputPricePerMillion: next.OutputPricePerMillion,
		CacheReadRatio: next.CacheReadRatio, CacheCreationRatio: next.CacheCreationRatio, CacheCreation5mRatio: next.CacheCreation5mRatio,
		CacheCreation1hRatio: next.CacheCreation1hRatio, ImageRatio: next.ImageRatio, AudioRatio: next.AudioRatio, AudioCompletionRatio: next.AudioCompletionRatio,
		IdentityUpdatedAt: proof.At.Unix(), CreatedAt: now}
	if err := tx.Create(&s).Error; err != nil {
		return result, err
	}
	updated := tx.Model(&ZTAPIModelConfig{}).Where("id = ? AND version = ? AND published = ?", old.ID, old.Version, false).Updates(map[string]any{
		"public_name": identity.public, "family": next.Family, "provider_family": next.ProviderFamily, "protocol": next.Protocol, "enabled_groups": next.EnabledGroups,
		"published": true, "publication_snapshot_id": s.ID, "version": s.ModelVersion, "updated_at": now,
		"input_price_per_million": next.InputPricePerMillion, "output_price_per_million": next.OutputPricePerMillion,
		"input_cost_per_million": next.InputCostPerMillion, "output_cost_per_million": next.OutputCostPerMillion,
	})
	if updated.Error != nil {
		return result, updated.Error
	}
	if updated.RowsAffected != 1 {
		return result, ErrZTAPIModelVersionConflict
	}
	if err := tx.Create(&ZTAPIAuditEvent{Action: "model.yunxin_image_native_launch_20261211", ModelConfigID: old.ID,
		PublicName: identity.public, Version: s.ModelVersion, OperatorID: operator, CreatedAt: now,
		Payload: common.MapToJsonStr(map[string]any{"supplier_proof_sha256": ztapiYunxinImageProbeSHA20261211, "request_id": proof.RequestID,
			"new_snapshot_id": s.ID, "old_snapshot_id": old.PublicationSnapshotID, "new_price_source_id": price.ID})}).Error; err != nil {
		return result, err
	}
	return ZTAPIYunxinRebalanceItemResult20261210{ConfigID: old.ID, SourceModel: source, PublicName: identity.public,
		OldVersion: old.Version, NewVersion: s.ModelVersion, OldSnapshotID: old.PublicationSnapshotID, NewSnapshotID: s.ID,
		NewSourceID: price.ID, PricePolicy: price.PricePolicy, AllowedChannelIDs: []int{2}}, nil
}

func BuildZTAPIYunxinImagePriceGate20261211() (map[string]ZTAPIReferralPriceGateItem, error) {
	items := make(map[string]ZTAPIReferralPriceGateItem, 15)
	for _, source := range ztapiYunxinImageOrder20261211 {
		price, err := buildZTAPIYunxinImagePrice20261211(source, ztapiYunxinImageIdentities20261211[source].id, 1)
		if err != nil {
			return nil, err
		}
		contract, err := types.ParseZTAPIMediaPriceContract(price.MediaPriceContractJSON)
		if err != nil {
			return nil, err
		}
		for _, rule := range contract.Rules {
			key := source + "/" + ZTAPIProtocolOpenAICompatible + "/channel:2/spec:" + rule.ID + "/" + rule.ID
			items[key] = ZTAPIReferralPriceGateItem{Key: key, CustomerRevenue: rule.SaleUSD[rule.ID], SupplierCostUpperBound: rule.CostUSD[rule.ID],
				UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0",
				ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true,
				Evidence: "Yunxin B-tier quotation " + price.QuotationCell + " / official standard image rates / generation-only receipt selection / 6.72 FX upper bound / " + ztapiYunxinImageProbeSHA20261211}
		}
	}
	return items, nil
}
