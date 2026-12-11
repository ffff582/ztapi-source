package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

type recoveryPlan struct {
	LastBaselineSnapshotID int64                                        `json:"last_baseline_snapshot_id"`
	Version                int                                          `json:"version"`
	Source                 string                                       `json:"source_commit"`
	Operator               int                                          `json:"operator_id"`
	EvidenceSHA            string                                       `json:"evidence_sha256"`
	StagedAt               int64                                        `json:"staged_at"`
	PreCatalogSHA          string                                       `json:"pre_catalog_sha256"`
	TargetCatalogSHA       string                                       `json:"target_catalog_sha256"`
	BaselineProofSHA       string                                       `json:"baseline_proof_sha256"`
	TransitionProofSHA     string                                       `json:"transition_proof_sha256"`
	SealedProofSHA         string                                       `json:"sealed_proof_sha256"`
	Result                 model.ZTAPIYunxinImageFullTierResult20261211 `json:"result"`
}

func digestBytes(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

func recoveryPlanPath(attestation string) string {
	return filepath.Join(filepath.Dir(attestation), "multiref-recovery.json")
}

func saveRecoveryPlan(path string, plan recoveryPlan) error {
	raw, err := common.Marshal(plan)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(raw, '\n')); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func reconstructRecoveryProofs(old model.ZTAPIReferralCostAttestation, oldRaw []byte, plan recoveryPlan, now time.Time) ([]byte, []byte, error) {
	if old.CatalogSHA256 != plan.PreCatalogSHA || digestBytes(oldRaw) != plan.BaselineProofSHA || old.ExpiresAt <= now.Unix() ||
		plan.StagedAt < old.VerifiedAt || plan.StagedAt <= 0 || plan.StagedAt > now.Unix() {
		return nil, nil, errors.New("multiref_recovery_baseline_proof_mismatch_or_expired")
	}
	transition, final, err := attestationPhases(old, plan.TargetCatalogSHA, time.Unix(plan.StagedAt, 0))
	if err != nil {
		return nil, nil, err
	}
	dual, err := encodeAttestation(transition)
	if err != nil || digestBytes(dual) != plan.TransitionProofSHA {
		return nil, nil, errors.New("multiref_recovery_transition_proof_mismatch")
	}
	sealed, err := encodeAttestation(final)
	if err != nil || digestBytes(sealed) != plan.SealedProofSHA {
		return nil, nil, errors.New("multiref_recovery_sealed_proof_mismatch")
	}
	return dual, sealed, nil
}

type catalogLocker func(context.Context, *gorm.DB, func(*gorm.DB) error) error
type catalogIdentityReader func(context.Context, *gorm.DB) (string, []string, error)

func restoreBaselineAfterAmbiguousCommit(ctx context.Context, db *gorm.DB, path, preHash string, preKeys []string,
	oldRaw, stagedRaw []byte, lock catalogLocker, identity catalogIdentityReader,
) error {
	err := lock(ctx, db, func(tx *gorm.DB) error {
		current, keys, err := identity(ctx, tx)
		if err != nil || current != preHash || !slices.Equal(keys, preKeys) {
			return errors.New("multiref_commit_uncertain_inspect_candidate_attestation")
		}
		payload, info, err := readPrivateFile(path, maxAttestation)
		if err != nil || (!bytes.Equal(payload, oldRaw) && !bytes.Equal(payload, stagedRaw)) {
			return errors.New("multiref_candidate_attestation_state_uncertain")
		}
		if bytes.Equal(payload, stagedRaw) && atomicReplaceChecked(path, info, stagedRaw, oldRaw) != nil {
			return errors.New("multiref_baseline_attestation_restore_failed")
		}
		return nil
	})
	if err != nil && !safeCode.MatchString(err.Error()) {
		return errors.New("multiref_commit_uncertain_inspect_candidate_attestation")
	}
	return err
}

func sealCommitted(ctx context.Context, db *gorm.DB, o options, old model.ZTAPIReferralCostAttestation, oldRaw []byte) (receipt, error) {
	var out receipt
	err := model.WithZTAPICatalogRecoveryLock(ctx, db, func(tx *gorm.DB) error {
		raw, _, err := readPrivateFile(recoveryPlanPath(o.attestation), maxAttestation)
		var plan recoveryPlan
		if err != nil || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil ||
			common.DecodeJsonStrict(bytes.NewReader(raw), &plan) != nil || plan.Version != 1 || plan.Source != o.source ||
			plan.Operator != o.operator || plan.EvidenceSHA != model.ZTAPIYunxinImageMultiRefEvidenceSHA20261211 {
			return errors.New("multiref_recovery_plan_not_verified")
		}
		dual, sealed, err := reconstructRecoveryProofs(old, oldRaw, plan, time.Now().UTC())
		if err != nil {
			return err
		}
		current, keys, err := model.ZTAPIReferralCatalogIdentity(ctx, tx)
		if err != nil || current != plan.TargetCatalogSHA || validateUnchangedGate(old.PriceGate, keys) != nil {
			return errors.New("multiref_recovery_target_catalog_not_committed")
		}
		result, err := readMultiRefAppends(tx, o.operator)
		if err != nil || !reflect.DeepEqual(result, plan.Result) {
			return errors.New("multiref_recovery_committed_snapshot_identity_failed")
		}
		if err := verifyMultiRefSnapshotDelta(tx, plan.LastBaselineSnapshotID, result); err != nil {
			return err
		}
		payload, info, err := readPrivateFile(o.attestation, maxAttestation)
		if err != nil || (!bytes.Equal(payload, dual) && !bytes.Equal(payload, sealed)) {
			return errors.New("multiref_commit_seal_uncertain_inspect_candidate_attestation")
		}
		// Check native readiness with the would-be sealed proof in this process only.
		// This deliberately does not require the (possibly expired) dual window.
		if err := checkSealedReadiness(ctx, tx, o.attestation, sealed); err != nil {
			return err
		}
		if bytes.Equal(payload, dual) && atomicReplaceChecked(o.attestation, info, dual, sealed) != nil {
			return errors.New("multiref_commit_seal_uncertain_inspect_candidate_attestation")
		}
		out = receipt{Action: o.action, PreCatalogSHA: plan.PreCatalogSHA, TargetCatalogSHA: current,
			RequiredKeyCount: len(keys), PriceGateAllowed: true, Result: result}
		return nil
	})
	if err != nil && !safeCode.MatchString(err.Error()) {
		return receipt{}, errors.New("multiref_commit_seal_uncertain_inspect_candidate_attestation")
	}
	return out, err
}

func verifyMultiRefSnapshotDelta(tx *gorm.DB, ceiling int64, result model.ZTAPIYunxinImageFullTierResult20261211) error {
	var got []int64
	if ceiling <= 0 || len(result.Models) != 3 || tx.Model(&model.ZTAPIModelPublicationSnapshot{}).
		Where("id > ?", ceiling).Order("id ASC").Limit(4).Pluck("id", &got).Error != nil {
		return errors.New("multiref_recovery_snapshot_corpus_delta_failed")
	}
	want := make([]int64, 0, len(result.Models))
	for _, row := range result.Models {
		if row.OldSnapshotID > ceiling || row.NewSnapshotID <= ceiling {
			return errors.New("multiref_recovery_snapshot_corpus_delta_failed")
		}
		want = append(want, row.NewSnapshotID)
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		return errors.New("multiref_recovery_snapshot_corpus_delta_failed")
	}
	return nil
}

func checkSealedReadiness(ctx context.Context, tx *gorm.DB, active string, sealed []byte) error {
	f, err := os.CreateTemp(filepath.Dir(active), ".multiref-recovery-check-*")
	if err != nil {
		return errors.New("multiref_recovery_readiness_proof_unavailable")
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(sealed)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil || os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", f.Name()) != nil {
		return errors.New("multiref_recovery_readiness_proof_unavailable")
	}
	defer os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", active)
	return checkReady(ctx, tx)
}

// Read the exact three append operations, with frozen snapshots and their
// supplier-evidence audit rows. This is used both before commit and on recovery.
func readMultiRefAppends(tx *gorm.DB, operator int) (model.ZTAPIYunxinImageFullTierResult20261211, error) {
	var result model.ZTAPIYunxinImageFullTierResult20261211
	var count int64
	if err := tx.Model(&model.ZTAPIModelConfig{}).Where("published = ?", true).Count(&count).Error; err != nil || count != 36 {
		return result, errors.New("multiref_recovery_publication_count_changed")
	}
	result.Before, result.After = int(count), int(count)
	for _, pin := range productionFullTierPublications {
		item, err := readMultiRefAppend(tx, pin, operator)
		if err != nil {
			return result, err
		}
		result.Models = append(result.Models, item)
	}
	return result, nil
}

func readMultiRefAppend(tx *gorm.DB, pin productionPublication, operator int) (model.ZTAPIYunxinImageFullTierItem20261211, error) {
	var item model.ZTAPIYunxinImageFullTierItem20261211
	var cfg model.ZTAPIModelConfig
	var old, next model.ZTAPIModelPublicationSnapshot
	errInvalid := errors.New("multiref_recovery_snapshot_delta_invalid")
	if tx.First(&cfg, pin.ConfigID).Error != nil || !cfg.Published || cfg.PublicName == nil || cfg.Version != pin.Version+1 ||
		cfg.PublicationSnapshotID <= pin.SnapshotID || tx.First(&old, pin.SnapshotID).Error != nil ||
		tx.First(&next, cfg.PublicationSnapshotID).Error != nil {
		return item, errInvalid
	}
	_, previousProtocol, err := types.BuildZTAPIYunxinImageFullTierProtocol20261211(cfg.SourceModel)
	if err != nil || old.ModelConfigID != cfg.ID || old.ModelVersion != pin.Version || old.PriceSourceID != pin.PriceSourceID ||
		old.ImageProtocolContractJSON != previousProtocol || old.PublicName != *cfg.PublicName || old.SourceModel != cfg.SourceModel {
		return item, errInvalid
	}
	_, targetProtocol, err := types.BuildZTAPIYunxinImageMultiRefProtocol20261211(cfg.SourceModel)
	var verificationIDs []int64
	if err != nil || common.UnmarshalJsonStr(next.VerificationIDs, &verificationIDs) != nil || len(verificationIDs) != 1 || verificationIDs[0] <= 0 {
		return item, errInvalid
	}
	want := old
	want.ID, want.ModelVersion, want.CreatedAt = cfg.PublicationSnapshotID, cfg.Version, next.CreatedAt
	want.ImageProtocolContractJSON, want.VerificationIDs = targetProtocol, fmt.Sprintf("[%d]", verificationIDs[0])
	if !reflect.DeepEqual(next, want) {
		return item, errInvalid
	}
	var v model.ZTAPIModelVerification
	if tx.First(&v, verificationIDs[0]).Error != nil || v.ModelConfigID != cfg.ID || v.ChannelID != 2 || v.OperatorID != operator ||
		v.ImageProtocolContractJSON != targetProtocol || !v.UsageReconciled || !v.NonStreamingPassed || !v.MediaResultValid {
		return item, errInvalid
	}
	var events []model.ZTAPIAuditEvent
	var audit struct {
		OldSnapshotID int64  `json:"old_snapshot_id"`
		NewSnapshotID int64  `json:"new_snapshot_id"`
		PriceSourceID int64  `json:"price_source_id"`
		Verification  int64  `json:"verification_id"`
		EvidenceSHA   string `json:"supplier_proof_sha256"`
		BaselineSHA   string `json:"baseline_supplier_proof_sha256"`
	}
	if tx.Where("action = ? AND model_config_id = ? AND version = ?", "model.yunxin_image_multiref_20261211", cfg.ID, cfg.Version).Limit(2).Find(&events).Error != nil ||
		len(events) != 1 || events[0].CreatedAt != next.CreatedAt || events[0].PublicName != old.PublicName || events[0].OperatorID != operator ||
		common.UnmarshalJsonStr(events[0].Payload, &audit) != nil || audit.OldSnapshotID != old.ID || audit.NewSnapshotID != next.ID ||
		audit.PriceSourceID != pin.PriceSourceID || audit.Verification != v.ID || audit.EvidenceSHA != model.ZTAPIYunxinImageMultiRefEvidenceSHA20261211 ||
		audit.BaselineSHA != model.ZTAPIYunxinImageFullTierEvidenceSHA20261211 {
		return item, errInvalid
	}
	return model.ZTAPIYunxinImageFullTierItem20261211{ConfigID: cfg.ID, PublicName: old.PublicName, OldVersion: old.ModelVersion,
		NewVersion: next.ModelVersion, OldSnapshotID: old.ID, NewSnapshotID: next.ID, PriceSourceID: next.PriceSourceID}, nil
}
