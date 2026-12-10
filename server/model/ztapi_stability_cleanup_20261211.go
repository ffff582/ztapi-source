package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errZTAPIStabilityPreview20261211 = errors.New("stability preview rollback")

const ztapiStabilityXcloudPriority20261211 = 30

type ZTAPIStabilityCleanupResult20261211 struct {
	Applied         bool     `json:"applied"`
	Published       int      `json:"published"`
	ChangedChannels []int    `json:"changed_channels"`
	ChangedModels   []string `json:"changed_models"`
}

type ztapiStabilityChannelCleanup struct {
	id      int
	keep    []string
	remove  []string
	disable bool
}

var ztapiStabilityCleanupTargets20261211 = []ztapiStabilityChannelCleanup{
	{id: 4, keep: []string{"claude-sonnet-5-5", "claude-fable-5-1", "claude-fable-5-2", "claude-haiku-5-5"}, remove: []string{"claude-fable-5", "claude-haiku-4-5-20251001"}},
	{id: 5, disable: true},
	{id: 6, disable: true},
	{id: 7, keep: []string{"gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-terra"}, remove: []string{"gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.5"}},
	{id: 8, keep: []string{"deepseek-v4.1-flash"}, remove: []string{"glm-5.2", "glm-5.3", "glm-5.3-flash", "kimi-k3", "qwen3.8-flash"}},
}

type ztapiStabilityClaudeRouteEvidence struct {
	xcloudRequestID string
	yunxinRequestID string
}

var ztapiStabilityClaudeRoutes20261211 = map[string]ztapiStabilityClaudeRouteEvidence{
	"claude-fable-5-1": {"202612102018088525921148268d9d6T9yYaX5n", "req_5a6fac13cc1e8a20"},
	"claude-haiku-5-5": {"202612102017480465566478268d9d631CGqzHl", "req_92ecfcc79f510b5e"},
}

func (p ztapiStabilityChannelCleanup) models(afterRead []string) (string, error) {
	for _, name := range afterRead {
		if !slices.Contains(p.keep, name) && !slices.Contains(p.remove, name) {
			return "", errors.New("production model inventory drifted")
		}
	}
	for _, name := range p.keep {
		if !slices.Contains(afterRead, name) {
			return "", errors.New("retained physical model is missing")
		}
	}
	return strings.Join(p.keep, ","), nil
}

// ApplyZTAPIStabilityChannelCleanup20261211 changes the catalog and runs the
// caller's attestation check against the same transaction, including previews.
func ApplyZTAPIStabilityChannelCleanup20261211(ctx context.Context, operator int, preview bool, check func(*gorm.DB) error) (ZTAPIStabilityCleanupResult20261211, error) {
	result := ZTAPIStabilityCleanupResult20261211{ChangedChannels: []int{}, ChangedModels: []string{}}
	if DB == nil || ctx == nil || operator <= 0 || check == nil {
		return result, errors.New("cleanup requires database, operator and attestation check")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	err := withZTAPICatalogWrite(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		before, err := loadZTAPIActivePublications(tx)
		if err != nil || len(before) != 33 {
			return errors.New("baseline published catalog does not match the authorized 33 models")
		}
		for _, row := range before {
			if slices.Contains(row.AllowedChannelIDs, 5) || slices.Contains(row.AllowedChannelIDs, 6) {
				return fmt.Errorf("retired channel is still authorized by %s", row.PublicName)
			}
		}
		for _, item := range ztapiStabilityCleanupTargets20261211 {
			var channel Channel
			if err := tx.Omit("key", "ztapi_key_ciphertext").Clauses(clause.Locking{Strength: "UPDATE"}).First(&channel, item.id).Error; err != nil {
				return err
			}
			if !channel.ZTAPIManaged || channel.GetBaseURL() != "https://www.xcloudtoken.com" || channel.GetPriority() != ztapiStabilityXcloudPriority20261211 {
				return fmt.Errorf("channel %d identity drifted", item.id)
			}
			cols := map[string]any{}
			if item.disable {
				if channel.Status != common.ChannelStatusEnabled && channel.Status != common.ChannelStatusManuallyDisabled {
					return fmt.Errorf("channel %d has unexpected status", item.id)
				}
				if channel.Status == common.ChannelStatusEnabled {
					channel.Status = common.ChannelStatusManuallyDisabled
					cols["status"] = channel.Status
				}
			} else {
				if channel.Status != common.ChannelStatusEnabled {
					return fmt.Errorf("retained channel %d is not enabled", item.id)
				}
				next, err := item.models(channel.GetModels())
				if err != nil {
					return fmt.Errorf("channel %d: %w", item.id, err)
				}
				if channel.Models != next {
					channel.Models = next
					cols["models"] = next
				}
			}
			if len(cols) == 0 {
				continue
			}
			if err := tx.Model(&Channel{}).Where("id = ?", item.id).Updates(cols).Error; err != nil {
				return err
			}
			if err := channel.UpdateAbilities(tx); err != nil {
				return err
			}
			if err := tx.Create(&ZTAPIAuditEvent{Action: "channel.stability_cleanup_20261211", OperatorID: operator, CreatedAt: common.GetTimestamp(),
				Payload: common.MapToJsonStr(map[string]any{"channel_id": item.id, "status": channel.Status, "retained_models": item.keep})}).Error; err != nil {
				return err
			}
			result.ChangedChannels = append(result.ChangedChannels, item.id)
		}
		legacyCount, gptCount, dualCount := 0, 0, 0
		for _, row := range before {
			if ztapiStabilityYunxinOnlyGPT20261211(row.SourceModel) {
				gptCount++
				if !slices.Equal(row.AllowedChannelIDs, []int{2}) || row.XcloudCostSourceID != 0 {
					return fmt.Errorf("unexpected GPT publication route: %s", row.PublicName)
				}
			}
			if approved, ok := ztapiStabilityClaudeRoutes20261211[row.SourceModel]; ok {
				dualCount++
				changed, err := ztapiApplyStabilityClaudeRouteTx20261211(tx, row, approved, operator)
				if err != nil {
					return fmt.Errorf("Claude route %s: %w", row.PublicName, err)
				}
				if changed {
					result.ChangedModels = append(result.ChangedModels, row.PublicName)
				}
				continue
			}
			if !ztapiRetiredClaudeXcloudPrimary20261211(row.SourceModel) {
				continue
			}
			legacyCount++
			if slices.Equal(row.AllowedChannelIDs, []int{2}) {
				continue
			}
			if !slices.Equal(row.AllowedChannelIDs, []int{2, 4}) || row.PricePolicy != string(ZTAPIPricePolicyXcloud20261114) {
				return fmt.Errorf("unexpected legacy publication: %s", row.PublicName)
			}
			var next ZTAPIModelPublicationSnapshot
			if err := tx.First(&next, row.SnapshotID).Error; err != nil {
				return err
			}
			next.AllowedChannelIDs = "[2]"
			if err := ztapiWriteStabilitySnapshotTx20261211(tx, row, &next, operator, "model.stability_cleanup_20261211",
				map[string]any{"allowed_channel_ids": []int{2}}); err != nil {
				return err
			}
			result.ChangedModels = append(result.ChangedModels, row.PublicName)
		}
		if legacyCount != 5 || gptCount != 3 || dualCount != len(ztapiStabilityClaudeRoutes20261211) {
			return errors.New("approved GPT and Claude publication inventory is incomplete")
		}
		if changed, err := reconcileZTAPIPublishedRoutesTx(tx); err != nil || changed {
			return errors.New("cleanup would strand a published model")
		}
		after, err := loadZTAPIActivePublications(tx)
		if err != nil {
			return err
		}
		oldCatalog, newCatalog := buildZTAPIPublicCatalog(before), buildZTAPIPublicCatalog(after)
		if len(oldCatalog) != 33 || len(newCatalog) != len(oldCatalog) {
			return errors.New("projected catalog count changed")
		}
		for i := range oldCatalog {
			oldCatalog[i].PricingVersion, newCatalog[i].PricingVersion = "", ""
		}
		if !reflect.DeepEqual(oldCatalog, newCatalog) {
			return errors.New("cleanup changed the public price or model contract")
		}
		if err := ztapiValidateStabilityFinalPublications20261211(before, after); err != nil {
			return err
		}
		result.Published = len(newCatalog)
		if err := check(tx); err != nil {
			return fmt.Errorf("stability attestation check: %w", err)
		}
		if preview {
			return errZTAPIStabilityPreview20261211
		}
		return nil
	})
	if errors.Is(err, errZTAPIStabilityPreview20261211) {
		return result, nil
	}
	if err == nil {
		result.Applied = true
		invalidateZTAPICatalogCaches()
	}
	return result, err
}

func ztapiWriteStabilitySnapshotTx20261211(tx *gorm.DB, row ZTAPIRuntimePublication, next *ZTAPIModelPublicationSnapshot, operator int, action string, payload map[string]any) error {
	if row.Version == math.MaxUint64 || next.PriceSourceID != row.PriceSourceID {
		return ErrZTAPIModelVersionConflict
	}
	next.ID, next.ModelVersion, next.CreatedAt = 0, row.Version+1, common.GetTimestamp()
	if err := tx.Create(next).Error; err != nil {
		return err
	}
	update := tx.Model(&ZTAPIModelConfig{}).Where("id = ? AND version = ? AND publication_snapshot_id = ? AND published = ?",
		row.ModelConfigID, row.Version, row.SnapshotID, true).
		Updates(map[string]any{"version": next.ModelVersion, "publication_snapshot_id": next.ID, "updated_at": next.CreatedAt})
	if update.Error != nil {
		return update.Error
	}
	if update.RowsAffected != 1 {
		return ErrZTAPIModelVersionConflict
	}
	payload["before_snapshot_id"], payload["snapshot_id"], payload["price_source_id"] = row.SnapshotID, next.ID, row.PriceSourceID
	return tx.Create(&ZTAPIAuditEvent{Action: action, OperatorID: operator, ModelConfigID: row.ModelConfigID,
		PublicName: row.PublicName, Version: next.ModelVersion, CreatedAt: next.CreatedAt, Payload: common.MapToJsonStr(payload)}).Error
}

func ztapiApplyStabilityClaudeRouteTx20261211(tx *gorm.DB, row ZTAPIRuntimePublication, approved ztapiStabilityClaudeRouteEvidence, operator int) (bool, error) {
	var next ZTAPIModelPublicationSnapshot
	if err := tx.First(&next, row.SnapshotID).Error; err != nil {
		return false, err
	}
	if row.PricePolicy != string(ZTAPIPricePolicyYunxinBTier20261210) {
		return false, errors.New("retail publication does not use the approved Yunxin price source")
	}
	routes := []int{ZTAPIStabilityPrimary20261211(row.SourceModel), 2}
	for _, id := range routes {
		if err := ztapiValidateStabilityPhysicalRouteTx20261211(tx, row, routes, id); err != nil {
			return false, err
		}
	}
	costID := row.XcloudCostSourceID
	if ztapiStabilityDualPair20261211(row.SourceModel, row.AllowedChannelIDs) && costID > 0 {
		if err := validateZTAPIStabilityAlternatePrice20261211(tx, &next); err != nil {
			return false, err
		}
		var saved []int
		if err := common.UnmarshalJsonStr(next.AllowedChannelIDs, &saved); err != nil {
			return false, err
		}
		if slices.Equal(saved, routes) {
			return false, nil
		}
	} else {
		if !slices.Equal(row.AllowedChannelIDs, []int{2}) || costID != 0 {
			return false, errors.New("unexpected starting routes for approved dual publication")
		}
		var config ZTAPIModelConfig
		if err := tx.First(&config, row.ModelConfigID).Error; err != nil {
			return false, err
		}
		var err error
		costID, err = ztapiStabilityClaudeCostSourceTx20261211(tx, config, &next, operator)
		if err != nil {
			return false, err
		}
	}
	encodedRoutes, err := common.Marshal(routes)
	if err != nil {
		return false, err
	}
	next.AllowedChannelIDs, next.XcloudCostSourceID = string(encodedRoutes), costID
	return true, ztapiWriteStabilitySnapshotTx20261211(tx, row, &next, operator, "model.stability_claude_dual_route_20261211", map[string]any{
		"allowed_channel_ids": routes, "xcloud_cost_source_id": costID,
		"xcloud_request_id": approved.xcloudRequestID, "yunxin_request_id": approved.yunxinRequestID,
	})
}

func ztapiStabilityClaudeCostSourceTx20261211(tx *gorm.DB, config ZTAPIModelConfig, retail *ZTAPIModelPublicationSnapshot, operator int) (int64, error) {
	const group = "claude-max"
	var candidates []ZTAPIModelPriceSource
	if err := tx.Where("model_config_id = ? AND source_model = ? AND price_policy = ? AND spend_tier = ?", config.ID, config.SourceModel, ZTAPIPricePolicyXcloud20261128, group).
		Order("version DESC, id DESC").Find(&candidates).Error; err != nil {
		return 0, err
	}
	for i := range candidates {
		if ValidateZTAPIStabilityAlternatePrice20261211(config.ID, config.SourceModel, retail.TokenPriceRulesJSON, &candidates[i]) == nil {
			return candidates[i].ID, nil
		}
	}
	var latest ZTAPIModelPriceSource
	if err := tx.Select("version").Where("model_config_id = ?", config.ID).Order("version DESC, id DESC").Take(&latest).Error; err != nil {
		return 0, err
	}
	if latest.Version == math.MaxUint64 {
		return 0, ErrZTAPIModelVersionConflict
	}
	source, err := BuildZTAPIXcloudPriceSource20261128(config, group, operator, "")
	if err != nil {
		return 0, err
	}
	source.Version, source.CreatedAt = latest.Version+1, common.GetTimestamp()
	if err := ValidateZTAPIStabilityAlternatePrice20261211(config.ID, config.SourceModel, retail.TokenPriceRulesJSON, &source); err != nil {
		return 0, err
	}
	if err := tx.Create(&source).Error; err != nil {
		return 0, err
	}
	return source.ID, nil
}

func ztapiValidateStabilityPhysicalRouteTx20261211(tx *gorm.DB, row ZTAPIRuntimePublication, routes []int, id int) error {
	var channel Channel
	if err := tx.Select("id", "type", "status", "base_url", "models", "model_mapping", "ztapi_managed", "priority").
		Clauses(clause.Locking{Strength: "UPDATE"}).First(&channel, id).Error; err != nil {
		return err
	}
	if !channel.ZTAPIManaged || channel.Status != common.ChannelStatusEnabled || !ztapiChannelTypeSupportsProtocol(channel.Type, row.Protocol) ||
		!slices.Contains(channel.GetModels(), row.SourceModel) {
		return fmt.Errorf("channel %d does not offer the approved Claude model", id)
	}
	if id == 2 && channel.GetPriority() >= ztapiStabilityXcloudPriority20261211 {
		return errors.New("Yunxin backup must have lower priority than the Xcloud primary")
	}
	physical := row.SourceModel
	if raw := strings.TrimSpace(channel.GetModelMapping()); raw != "" {
		var mappings map[string]string
		if common.RejectDuplicateJsonObjectMembers(strings.NewReader(raw)) != nil || common.UnmarshalJsonStr(raw, &mappings) != nil || mappings == nil {
			return fmt.Errorf("channel %d has malformed model mapping", id)
		}
		seen := map[string]bool{physical: true}
		for next := mappings[physical]; next != "" && next != physical; next = mappings[physical] {
			if seen[next] {
				return fmt.Errorf("channel %d has a model mapping cycle", id)
			}
			seen[next], physical = true, next
		}
	}
	if err := ValidateZTAPIYunxinBTierPublicationRoute20261211(row.SourceModel, routes, id, channel.GetBaseURL(), physical); err != nil {
		return fmt.Errorf("channel %d: %w", id, err)
	}
	for _, group := range row.Groups {
		var count int64
		if err := tx.Model(&Ability{}).Where("channel_id = ? AND model = ? AND enabled = ?", id, row.SourceModel, true).
			Where(clause.Eq{Column: clause.Column{Name: "group"}, Value: group}).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("channel %d is not enabled for an approved publication group", id)
		}
	}
	return nil
}

func ztapiValidateStabilityFinalPublications20261211(before, after []ZTAPIRuntimePublication) error {
	if len(before) != len(after) {
		return errors.New("published model count changed")
	}
	for i, old := range before {
		new := after[i]
		if new.ModelConfigID != old.ModelConfigID || new.PriceSourceID != old.PriceSourceID || new.PriceSourceVersion != old.PriceSourceVersion {
			return fmt.Errorf("retail price source changed: %s", old.PublicName)
		}
		want := old.AllowedChannelIDs
		if _, dual := ztapiStabilityClaudeRoutes20261211[old.SourceModel]; dual {
			want = []int{2, 4}
			if new.XcloudCostSourceID <= 0 || (old.XcloudCostSourceID != 0 && new.XcloudCostSourceID != old.XcloudCostSourceID) {
				return fmt.Errorf("unexpected Claude alternate price source: %s", old.PublicName)
			}
		} else if new.XcloudCostSourceID != old.XcloudCostSourceID {
			return fmt.Errorf("unexpected alternate price change: %s", old.PublicName)
		} else if ztapiRetiredClaudeXcloudPrimary20261211(old.SourceModel) || ztapiStabilityYunxinOnlyGPT20261211(old.SourceModel) {
			want = []int{2}
		}
		if !slices.Equal(want, new.AllowedChannelIDs) {
			return fmt.Errorf("unexpected final publication routes: %s", old.PublicName)
		}
	}
	return nil
}
