package model

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ZTAPIYunxinImageFullTierResult20261211 struct {
	Before int                                    `json:"before"`
	After  int                                    `json:"after"`
	Models []ZTAPIYunxinImageFullTierItem20261211 `json:"models"`
}

type ZTAPIYunxinImageFullTierItem20261211 struct {
	ConfigID      int    `json:"config_id"`
	PublicName    string `json:"public_name"`
	OldVersion    uint64 `json:"old_version"`
	NewVersion    uint64 `json:"new_version"`
	OldSnapshotID int64  `json:"old_snapshot_id"`
	NewSnapshotID int64  `json:"new_snapshot_id"`
	PriceSourceID int64  `json:"price_source_id"`
}

var errZTAPIYunxinImageFullTierPreview20261211 = errors.New("fulltiers_preview_rollback")

// ApplyZTAPIYunxinImageFullTier20261211 checks both cost identities under the
// catalog lock. The caller must stage coverage before the SQL commit and seal
// its candidate attestation immediately afterward.
func ApplyZTAPIYunxinImageFullTier20261211(ctx context.Context, operator int, raw []byte, preview bool, checkBaseline, checkAndStage func(*gorm.DB) error) (ZTAPIYunxinImageFullTierResult20261211, error) {
	var result ZTAPIYunxinImageFullTierResult20261211
	if DB == nil || ctx == nil || operator <= 0 || checkBaseline == nil || checkAndStage == nil {
		return result, errors.New("fulltiers_missing_transaction_authority")
	}
	now := time.Now().UTC()
	proof, err := verifyZTAPIYunxinImageFullTierEvidence20261211(raw, now)
	if err != nil {
		return result, err
	}
	return applyZTAPIYunxinImageFullTierTransaction20261211(ctx, operator, proof, now, preview, checkBaseline, checkAndStage)
}

func applyZTAPIYunxinImageFullTierTransaction20261211(ctx context.Context, operator int, proof map[string][]ztapiYunxinImageFullTierProbe20261211, now time.Time, preview bool, checkBaseline, checkAndStage func(*gorm.DB) error) (ZTAPIYunxinImageFullTierResult20261211, error) {
	var result ZTAPIYunxinImageFullTierResult20261211
	err := withZTAPICatalogWrite(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		before, err := loadZTAPIActivePublications(tx)
		if err != nil || len(before) != 36 || len(buildZTAPIPublicCatalog(before)) != 36 {
			return errors.New("fulltiers_baseline_not_thirty_six")
		}
		result.Before = len(before)
		if err := checkBaseline(tx); err != nil {
			return err
		}
		if err := checkZTAPIYunxinImageFullTierChannel20261211(tx); err != nil {
			return err
		}
		deltas := make(map[string]ZTAPIYunxinImageFullTierItem20261211, 3)
		for _, source := range ztapiYunxinImageOrder20261211 {
			item, err := appendZTAPIYunxinImageFullTierSnapshot20261211(tx, source, proof[source], operator, now.Unix())
			if err != nil {
				return err
			}
			deltas[item.PublicName] = item
			result.Models = append(result.Models, item)
		}
		after, err := loadZTAPIActivePublications(tx)
		if err != nil || len(after) != 36 || len(buildZTAPIPublicCatalog(after)) != 36 {
			return errors.New("fulltiers_target_not_thirty_six")
		}
		result.After = len(after)
		byID := make(map[int]ZTAPIRuntimePublication, len(after))
		for _, item := range after {
			byID[item.ModelConfigID] = item
		}
		for _, old := range before {
			if item, changed := deltas[old.PublicName]; changed {
				if old.ModelConfigID != item.ConfigID || old.SnapshotID != item.OldSnapshotID || old.Version != item.OldVersion {
					return errors.New("fulltiers_target_baseline_identity_changed")
				}
				contract, _, err := types.BuildZTAPIYunxinImageFullTierProtocol20261211(old.SourceModel)
				if err != nil {
					return err
				}
				old.Version, old.SnapshotID, old.ImageProtocolContract = item.NewVersion, item.NewSnapshotID, &contract
			}
			if !reflect.DeepEqual(old, byID[old.ModelConfigID]) {
				return errors.New("fulltiers_unexpected_publication_delta")
			}
		}
		quoted, err := loadZTAPIQuotedPublications(tx)
		if err != nil {
			return errors.New("fulltiers_public_quote_gate_failed")
		}
		for _, item := range result.Models {
			if !slices.ContainsFunc(quoted, func(pub ZTAPIRuntimePublication) bool {
				return pub.ModelConfigID == item.ConfigID && pub.SnapshotID == item.NewSnapshotID
			}) {
				return errors.New("fulltiers_public_quote_gate_filtered_target")
			}
		}
		if err := checkAndStage(tx); err != nil {
			return err
		}
		if preview {
			return errZTAPIYunxinImageFullTierPreview20261211
		}
		return nil
	})
	if preview && errors.Is(err, errZTAPIYunxinImageFullTierPreview20261211) {
		return result, nil
	}
	if err == nil {
		invalidateZTAPICatalogCaches()
	}
	return result, err
}

func checkZTAPIYunxinImageFullTierChannel20261211(tx *gorm.DB) error {
	var channel Channel
	if err := tx.Select("id", "type", "status", "ztapi_managed", "base_url", "group", "models", "model_mapping").
		Clauses(clause.Locking{Strength: "UPDATE"}).First(&channel, 2).Error; err != nil {
		return err
	}
	if !channel.ZTAPIManaged || channel.Type != constant.ChannelTypeOpenAI || channel.Status != common.ChannelStatusEnabled ||
		!slices.Contains(channel.GetGroups(), "default") {
		return errors.New("fulltiers_channel_baseline_changed")
	}
	var mapping map[string]string
	raw := channel.GetModelMapping()
	if common.RejectDuplicateJsonObjectMembers(strings.NewReader(raw)) != nil || common.UnmarshalJsonStr(raw, &mapping) != nil {
		return errors.New("fulltiers_channel_mapping_invalid")
	}
	for _, source := range ztapiYunxinImageOrder20261211 {
		physical := types.ZTAPIYunxinImagePhysicalModel20261211(source)
		if !types.IsZTAPIYunxinImageRoute20261211(channel.Id, channel.GetBaseURL(), source, physical) || mapping[source] != physical ||
			(mapping[physical] != "" && mapping[physical] != physical) || !slices.Contains(channel.GetModels(), source) {
			return errors.New("fulltiers_channel_mapping_changed")
		}
		var route Ability
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(&Ability{Group: "default", Model: source, ChannelId: 2}).Take(&route).Error; err != nil || !route.Enabled {
			return errors.New("fulltiers_default_route_not_enabled")
		}
	}
	return nil
}

func appendZTAPIYunxinImageFullTierSnapshot20261211(tx *gorm.DB, source string, probes []ztapiYunxinImageFullTierProbe20261211, operator int, now int64) (ZTAPIYunxinImageFullTierItem20261211, error) {
	var item ZTAPIYunxinImageFullTierItem20261211
	id := ztapiYunxinImageIdentities20261211[source]
	var config ZTAPIModelConfig
	if err := tx.First(&config, id.id).Error; err != nil {
		return item, err
	}
	if config.SourceModel != source || config.PublicName == nil || *config.PublicName != id.public ||
		!config.Published || config.PublicationSnapshotID <= 0 || config.Version == ^uint64(0) ||
		config.Protocol != ZTAPIProtocolOpenAICompatible || config.ProviderFamily != ZTAPIProviderOpenAI || config.Family != ZTAPIModelFamilyOpenAI {
		return item, errors.New("fulltiers_config_baseline_changed")
	}
	var old ZTAPIModelPublicationSnapshot
	if err := tx.First(&old, config.PublicationSnapshotID).Error; err != nil {
		return item, err
	}
	var price ZTAPIModelPriceSource
	if err := tx.First(&price, old.PriceSourceID).Error; err != nil {
		return item, err
	}
	_, legacy, err := types.BuildZTAPIYunxinImageProtocol20261211(source)
	if err != nil || old.ModelVersion != config.Version || old.ImageProtocolContractJSON != legacy ||
		!slices.Equal(old.Groups(), []string{"default"}) || validateZTAPIYunxinImageSnapshot20261211(&price, &old) != nil {
		return item, errors.New("fulltiers_requires_exact_v2_baseline")
	}
	_, protocol, err := types.BuildZTAPIYunxinImageFullTierProtocol20261211(source)
	if err != nil {
		return item, err
	}
	// Record one actual edit's metering in the verification row, not an
	// invented aggregate. The audit row records the exact sampled capabilities.
	if len(probes) < 2 || probes[0].Op != "edit" || probes[0].Size != "1024x1024" || probes[0].Quality != "low" {
		return item, errors.New("fulltiers_missing_model_samples")
	}
	sample := probes[0]
	usage, err := types.ParseZTAPIGPTImage2NativeUsage(string(sample.Usage))
	if err != nil {
		return item, err
	}
	v := ZTAPIModelVerification{Modality: ZTAPIModalityImage, ModelConfigID: config.ID, ChannelID: 2, Protocol: old.Protocol,
		NonStreamingPassed: true, UsageReconciled: true, MediaResultValid: true, StatusCategory: "verified",
		LatencyMilliseconds: sample.Latency, PromptTokens: int(usage["text_input"] + usage["image_input"]),
		CompletionTokens: int(usage["image_output"]), TotalTokens: int(usage["text_input"] + usage["image_input"] + usage["image_output"]),
		ImageProtocolContractJSON: protocol, OperatorID: operator, VerifiedAt: sample.At.Unix()}
	if err := tx.Create(&v).Error; err != nil {
		return item, err
	}
	next := old
	next.ID, next.ModelVersion, next.CreatedAt, next.ImageProtocolContractJSON = 0, config.Version+1, now, protocol
	next.VerificationIDs = fmt.Sprintf("[%d]", v.ID)
	if err := tx.Create(&next).Error; err != nil {
		return item, err
	}
	want := old
	want.ID, want.ModelVersion, want.CreatedAt, want.ImageProtocolContractJSON, want.VerificationIDs = next.ID, next.ModelVersion, now, protocol, next.VerificationIDs
	if next.ID == old.ID || !reflect.DeepEqual(next, want) {
		return item, errors.New("fulltiers_snapshot_commercial_authority_changed")
	}
	updated := tx.Model(&ZTAPIModelConfig{}).
		Where("id = ? AND version = ? AND publication_snapshot_id = ? AND published = ?", config.ID, config.Version, old.ID, true).
		UpdateColumns(map[string]any{"publication_snapshot_id": next.ID, "version": next.ModelVersion})
	if updated.Error != nil {
		return item, updated.Error
	}
	if updated.RowsAffected != 1 {
		return item, ErrZTAPIModelVersionConflict
	}
	samples := make([]map[string]string, 0, len(probes))
	for _, p := range probes {
		samples = append(samples, map[string]string{"operation": p.Op, "requested_size": p.Size, "quality": p.Quality, "request_id": p.RequestID,
			"returned_dimensions": fmt.Sprintf("%dx%d", p.Image.Width, p.Image.Height)})
	}
	if err := tx.Create(&ZTAPIAuditEvent{Action: "model.yunxin_image_fulltiers_20261211", ModelConfigID: config.ID,
		PublicName: id.public, Version: next.ModelVersion, OperatorID: operator, CreatedAt: now,
		Payload: common.MapToJsonStr(map[string]any{"supplier_proof_sha256": ZTAPIYunxinImageFullTierEvidenceSHA20261211,
			"baseline_supplier_proof_sha256": ztapiYunxinImageProbeSHA20261211, "samples": samples,
			"coverage":        "nine requested generation tiers across models including V2; one square/low edit per model; not a per-model full matrix",
			"old_snapshot_id": old.ID, "new_snapshot_id": next.ID, "price_source_id": next.PriceSourceID, "verification_id": v.ID})}).Error; err != nil {
		return item, err
	}
	return ZTAPIYunxinImageFullTierItem20261211{ConfigID: config.ID, PublicName: id.public, OldVersion: config.Version,
		NewVersion: next.ModelVersion, OldSnapshotID: old.ID, NewSnapshotID: next.ID, PriceSourceID: next.PriceSourceID}, nil
}
