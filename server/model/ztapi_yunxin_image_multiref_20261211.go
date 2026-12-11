package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

// ApplyZTAPIYunxinImageMultiRef20261211 advances only the three frozen
// full-tier V3 snapshots. Both cost checks run under the catalog write lock.
func ApplyZTAPIYunxinImageMultiRef20261211(ctx context.Context, operator int, raw []byte, preview bool, checkBaseline, checkAndStage func(*gorm.DB) error) (ZTAPIYunxinImageFullTierResult20261211, error) {
	if DB == nil || ctx == nil || operator <= 0 || checkBaseline == nil || checkAndStage == nil {
		return ZTAPIYunxinImageFullTierResult20261211{}, errors.New("multiref_missing_transaction_authority")
	}
	now := time.Now().UTC()
	proof, err := verifyZTAPIYunxinImageMultiRefEvidence20261211(raw, now)
	if err != nil {
		return ZTAPIYunxinImageFullTierResult20261211{}, err
	}
	return applyZTAPIYunxinImageMultiRefTransaction20261211(ctx, operator, proof, now, preview, checkBaseline, checkAndStage)
}

func applyZTAPIYunxinImageMultiRefTransaction20261211(ctx context.Context, operator int, proof map[string]ztapiYunxinImageMultiRefProbe20261211,
	now time.Time, preview bool, checkBaseline, checkAndStage func(*gorm.DB) error,
) (ZTAPIYunxinImageFullTierResult20261211, error) {
	return applyZTAPIYunxinImageProtocolUpgrade20261211(ctx, preview, "multiref", checkBaseline, checkAndStage,
		types.BuildZTAPIYunxinImageMultiRefProtocol20261211, func(tx *gorm.DB, source string) (ZTAPIYunxinImageFullTierItem20261211, error) {
			return appendZTAPIYunxinImageMultiRef20261211(tx, source, proof[source], operator, now.Unix())
		})
}

func appendZTAPIYunxinImageMultiRef20261211(tx *gorm.DB, source string, sample ztapiYunxinImageMultiRefProbe20261211, operator int, now int64) (ZTAPIYunxinImageFullTierItem20261211, error) {
	var item ZTAPIYunxinImageFullTierItem20261211
	_, fullTiers, err := types.BuildZTAPIYunxinImageFullTierProtocol20261211(source)
	if err != nil {
		return item, err
	}
	config, old, err := loadZTAPIYunxinImageUpgradeBaseline20261211(tx, source, fullTiers, "multiref_requires_exact_fulltiers_baseline")
	if err != nil {
		return item, err
	}
	next, protocol, err := types.BuildZTAPIYunxinImageMultiRefProtocol20261211(source)
	if err != nil || !types.IsZTAPIYunxinImageMultiRefProtocol20261211(next) || protocol == old.ImageProtocolContractJSON {
		return item, errors.New("multiref_target_protocol_invalid")
	}
	if sample.ID != config.ID || sample.Model != next.UpstreamModel || sample.Alias != old.PublicName || sample.InputCount != 3 || sample.RequestID == "" {
		return item, errors.New("multiref_model_evidence_identity_failed")
	}
	usage, err := types.ParseZTAPIGPTImage2NativeUsage(string(sample.Usage))
	if err != nil || usage["image_input"] <= 0 || usage["text_input"] <= 0 || usage["image_output"] <= 0 {
		return item, errors.New("multiref_model_evidence_usage_failed")
	}
	v := ZTAPIModelVerification{Modality: ZTAPIModalityImage, ModelConfigID: config.ID, ChannelID: 2, Protocol: old.Protocol,
		NonStreamingPassed: true, UsageReconciled: true, MediaResultValid: true, StatusCategory: "verified",
		LatencyMilliseconds: sample.Latency, PromptTokens: int(usage["text_input"] + usage["image_input"]),
		CompletionTokens: int(usage["image_output"]), TotalTokens: int(usage["text_input"] + usage["image_input"] + usage["image_output"]),
		ImageProtocolContractJSON: protocol, OperatorID: operator, VerifiedAt: sample.At.Unix()}
	return appendZTAPIYunxinImageProtocolSnapshot20261211(tx, config, old, v, now, "model.yunxin_image_multiref_20261211", map[string]any{
		"supplier_proof_sha256":          ZTAPIYunxinImageMultiRefEvidenceSHA20261211,
		"baseline_supplier_proof_sha256": ZTAPIYunxinImageFullTierEvidenceSHA20261211,
		"request_id":                     sample.RequestID, "operation": "edit", "actual_input_files": sample.InputCount,
		"actual_input_mime_types": sample.InputMIMEs, "image_input_tokens": usage["image_input"],
		"supplier_debit_points": sample.Delta, "contract_max_files": next.Edit.MaxInputFiles,
		"coverage": "one mixed PNG/JPEG/WebP three-file supplier edit per model; ten-file limit is offline contract coverage only",
	})
}
