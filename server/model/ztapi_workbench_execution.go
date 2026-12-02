package model

import (
	"context"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const (
	ZTAPIWorkbenchInlineImageInputs      = "inline-base64-v1"
	ZTAPIWorkbenchMaxInputTokensPerImage = 1000000
	ZTAPIWorkbenchNativeSonnetModel      = "zt-claude-sonnet-5.5"
	ZTAPIWorkbenchNativeSonnetSource     = "claude-sonnet-5-5"
	ZTAPIWorkbenchNativeSonnetChannel    = 4
	ZTAPIWorkbenchDeepSeekModel          = "zt-deepseek-v4-pro"
	ZTAPIWorkbenchDeepSeekSource         = "deepseek-v4-pro"
	ZTAPIWorkbenchDeepSeekChannel        = 2
	ZTAPIWorkbenchDeepSeekOrigin         = ZTAPIWorkbenchOpusBetaOrigin
	ZTAPIWorkbenchKimiResponsesModel     = "zt-kimi-k2.7-code"
	ZTAPIWorkbenchKimiResponsesSource    = "kimi-k2.7-code"
	ZTAPIWorkbenchKimiResponsesChannel   = 2
	ZTAPIWorkbenchKimiResponsesOrigin    = "https://ai.yunxinapi.com/hub"
)

// ZTAPIWorkbenchExecution is a trusted deployment pin, never client input.
// ReceiptSHA256 identifies the independently reviewed route/accounting receipt.
type ZTAPIWorkbenchExecution struct {
	Role                   string `json:"role"`
	ClientProtocol         string `json:"client_protocol"`
	UpstreamProtocol       string `json:"upstream_protocol"`
	SourceModel            string `json:"source_model"`
	UpstreamModel          string `json:"upstream_model"`
	PriceSourceID          int64  `json:"price_source_id"`
	PriceSourceVersion     uint64 `json:"price_source_version"`
	ReceiptSHA256          string `json:"receipt_sha256"`
	ImageInputs            string `json:"image_inputs,omitempty"`
	MaxInputTokensPerImage int    `json:"max_input_tokens_per_image,omitempty"`
	ImageReceiptSHA256     string `json:"image_receipt_sha256,omitempty"`
	ImageProbeBodySHA256   string `json:"image_probe_body_sha256,omitempty"`
}

func (e ZTAPIWorkbenchExecution) UsesInlineImages() bool {
	return e.ImageInputs == ZTAPIWorkbenchInlineImageInputs &&
		(e.ClientProtocol == "responses" && e.UpstreamProtocol == "responses" || e.UsesNativeSonnetMessages()) &&
		e.MaxInputTokensPerImage >= 1 && e.MaxInputTokensPerImage <= ZTAPIWorkbenchMaxInputTokensPerImage
}

func (e ZTAPIWorkbenchExecution) UsesNativeSonnetMessages() bool {
	return e.Role == "project" && e.ClientProtocol == "messages" && e.UpstreamProtocol == "messages" &&
		e.SourceModel == ZTAPIWorkbenchNativeSonnetSource && e.UpstreamModel == ZTAPIWorkbenchNativeSonnetSource
}

func (e ZTAPIWorkbenchExecution) UsesNativeDeepSeekResponses() bool {
	return e.Role == "project" && e.ClientProtocol == "responses" && e.UpstreamProtocol == "responses" &&
		e.SourceModel == ZTAPIWorkbenchDeepSeekSource && e.UpstreamModel == ZTAPIWorkbenchDeepSeekSource &&
		e.ImageInputs == "" && e.MaxInputTokensPerImage == 0 && e.ImageReceiptSHA256 == "" && e.ImageProbeBodySHA256 == ""
}

type workbenchExecutionContextKey struct{}

func WithZTAPIWorkbenchExecution(ctx context.Context, execution ZTAPIWorkbenchExecution) context.Context {
	return context.WithValue(ctx, workbenchExecutionContextKey{}, execution)
}

func ZTAPIWorkbenchExecutionFromContext(ctx context.Context) (ZTAPIWorkbenchExecution, bool) {
	execution, ok := ctx.Value(workbenchExecutionContextKey{}).(ZTAPIWorkbenchExecution)
	return execution, ok
}

// ZTAPIWorkbenchCurrentDirectChannel checks current database state rather
// than accepting a stale publication/ability cache as execution authority.
func ZTAPIWorkbenchCurrentDirectChannel(ctx context.Context, pub *ZTAPIRuntimePublication, group string, channelID int) (*Channel, error) {
	if DB == nil || pub == nil || group == "" || group == "auto" || !slices.Contains(pub.AllowedChannelIDs, channelID) {
		return nil, ErrZTAPIModelNotPublic
	}
	db := DB.WithContext(ctx)
	var snapshot ZTAPIModelPublicationSnapshot
	err := db.Table("ztapi_model_publication_snapshots AS s").Select("s.*").
		Joins(`JOIN ztapi_model_configs AS c ON c.publication_snapshot_id = s.id
			AND c.id = s.model_config_id AND c.version = s.model_version AND c.public_name = s.public_name
			AND c.source_model = s.source_model AND c.protocol = s.protocol AND c.provider_family = s.provider_family`).
		Joins("JOIN ztapi_model_price_sources AS p ON p.id = s.price_source_id AND p.model_config_id = s.model_config_id").
		Where("s.id = ? AND c.published = ? AND p.version = ?", pub.SnapshotID, true, pub.PriceSourceVersion).Take(&snapshot).Error
	if err != nil {
		return nil, err
	}
	if snapshot.ModelConfigID != pub.ModelConfigID || snapshot.ModelVersion != pub.Version ||
		snapshot.PublicName != pub.PublicName || snapshot.SourceModel != pub.SourceModel ||
		snapshot.Protocol != pub.Protocol || snapshot.ProviderFamily != pub.ProviderFamily ||
		snapshot.PriceSourceID != pub.PriceSourceID || !slices.Contains(snapshot.ChannelIDs(), channelID) ||
		!ztapiGroupAllowed(snapshot.Groups(), group) {
		return nil, ErrZTAPIModelNotPublic
	}
	var ability Ability
	if err := db.Where(commonGroupCol+" = ? AND model = ? AND channel_id = ? AND enabled = ?",
		group, pub.SourceModel, channelID, true).Take(&ability).Error; err != nil {
		return nil, err
	}
	if ability.Group != group || ability.Model != pub.SourceModel {
		return nil, ErrZTAPIModelGroupForbidden
	}
	var channel Channel
	if err := db.Where("id = ? AND status = ?", channelID, common.ChannelStatusEnabled).Take(&channel).Error; err != nil {
		return nil, err
	}
	return &channel, nil
}

// ZTAPIWorkbenchMappedModel resolves the same chain used by the relay, but
// rejects ambiguous JSON rather than treating it as evidence for execution.
func ZTAPIWorkbenchMappedModel(raw, source string) string {
	if raw = strings.TrimSpace(raw); raw == "" {
		return source
	}
	mapping := map[string]string{}
	if common.RejectDuplicateJsonObjectMembers(strings.NewReader(raw)) != nil ||
		common.DecodeJsonStrict(strings.NewReader(raw), &mapping) != nil || mapping == nil {
		return ""
	}
	seen := map[string]bool{}
	for current := source; !seen[current]; current = mapping[current] {
		if next := mapping[current]; next == "" || next == current {
			return current
		}
		seen[current] = true
	}
	return ""
}
