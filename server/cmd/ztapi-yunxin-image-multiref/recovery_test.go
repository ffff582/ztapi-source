package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMultiRefRecoveryLockDoesNotCreateMissingRow(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "lock.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.ZTAPICatalogLock{}, &model.ZTAPIModelConfig{}))
	called := false
	fn := func(*gorm.DB) error { called = true; return nil }
	require.Error(t, model.WithZTAPICatalogRecoveryLock(context.Background(), db, fn))
	require.False(t, called)
	var count int64
	require.NoError(t, db.Model(&model.ZTAPICatalogLock{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Create(&model.ZTAPICatalogLock{ID: 1}).Error)
	require.NoError(t, model.WithZTAPICatalogRecoveryLock(context.Background(), db, fn))
	require.True(t, called)
}

func TestMultiRefExpiredTransitionRecoveryRequiresExactBytesAndActiveBaseline(t *testing.T) {
	staged := time.Unix(1_797_000_000, 0)
	old := model.ZTAPIReferralCostAttestation{Version: 1, CatalogSHA256: strings.Repeat("a", 64),
		VerifiedAt: staged.Add(-time.Hour).Unix(), ExpiresAt: staged.Add(time.Hour).Unix(), PriceGate: multiRefGateFixture(t)}
	raw, err := encodeAttestation(old)
	require.NoError(t, err)
	transition, sealed, err := attestationPhases(old, strings.Repeat("b", 64), staged)
	require.NoError(t, err)
	dual, err := encodeAttestation(transition)
	require.NoError(t, err)
	final, err := encodeAttestation(sealed)
	require.NoError(t, err)
	plan := recoveryPlan{BaselineProofSHA: digestBytes(raw), TransitionProofSHA: digestBytes(dual), SealedProofSHA: digestBytes(final),
		StagedAt: staged.Unix(), PreCatalogSHA: old.CatalogSHA256, TargetCatalogSHA: sealed.CatalogSHA256}
	now := staged.Add(31 * time.Minute)
	wantDual, wantFinal, err := reconstructRecoveryProofs(old, raw, plan, now)
	require.NoError(t, err)
	require.Equal(t, dual, wantDual)
	require.Equal(t, final, wantFinal)
	_, _, err = reconstructRecoveryProofs(old, raw, plan, staged.Add(time.Hour))
	require.Error(t, err)
	_, _, err = reconstructRecoveryProofs(old, append(raw, ' '), plan, now)
	require.Error(t, err)
	plan.TransitionProofSHA = strings.Repeat("c", 64)
	_, _, err = reconstructRecoveryProofs(old, raw, plan, now)
	require.Error(t, err)
}

func TestMultiRefAmbiguousCommitNeverRestoresWithoutExclusiveRead(t *testing.T) {
	for _, tc := range []struct {
		name, live  string
		lockFails   bool
		wantRestore bool
	}{
		{"lock unavailable", "old", true, false}, {"late commit visible under lock", "new", false, false},
		{"rollback confirmed under lock", "old", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "attestation.json")
			require.NoError(t, os.WriteFile(path, []byte("staged"), 0o600))
			locked := false
			lock := func(_ context.Context, _ *gorm.DB, fn func(*gorm.DB) error) error {
				if tc.lockFails {
					return errors.New("cannot lock")
				}
				locked = true
				defer func() { locked = false }()
				err := fn(nil)
				raw, readErr := os.ReadFile(path)
				require.NoError(t, readErr)
				if tc.wantRestore {
					require.Equal(t, "original", string(raw))
				}
				return err
			}
			keys := []string{"cost"}
			identity := func(context.Context, *gorm.DB) (string, []string, error) {
				require.True(t, locked)
				return tc.live, keys, nil
			}
			err := restoreBaselineAfterAmbiguousCommit(context.Background(), nil, path, "old", keys, []byte("original"), []byte("staged"), lock, identity)
			raw, readErr := os.ReadFile(path)
			require.NoError(t, readErr)
			if tc.wantRestore {
				require.NoError(t, err)
				require.Equal(t, "original", string(raw))
			} else {
				require.Error(t, err)
				require.Equal(t, "staged", string(raw))
			}
		})
	}
}

func TestMultiRefRecoverSealAfterCommitAndTransitionExpiry(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	staged := now.Add(-45 * time.Minute)
	o := options{action: "recover-seal", attestation: filepath.Join(t.TempDir(), "attestation.json"), source: strings.Repeat("a", 40), operator: 1}
	t.Setenv("ZTAPI_SOURCE_COMMIT", o.source)
	t.Setenv("ZTAPI_REFERRAL_WORKER_ENABLED", "true")
	t.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", o.attestation)
	finance, worker := model.ZTAPIReferralFinanceCapabilityCheck, model.ZTAPIReferralWorkerCapabilityCheck
	model.ZTAPIReferralFinanceCapabilityCheck = func(context.Context) bool { return true }
	model.ZTAPIReferralWorkerCapabilityCheck = func(time.Time) bool { return true }
	t.Cleanup(func() {
		model.ZTAPIReferralFinanceCapabilityCheck, model.ZTAPIReferralWorkerCapabilityCheck = finance, worker
	})
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "recovery.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.ZTAPICatalogLock{}, &model.ZTAPIModelConfig{}, &model.ZTAPIModelPublicationSnapshot{},
		&model.ZTAPIModelPriceSource{}, &model.ZTAPIModelVerification{}, &model.ZTAPIAuditEvent{}, &model.Channel{}, &model.Option{}))
	create := func(row any) {
		t.Helper()
		require.NoError(t, db.Session(&gorm.Session{SkipHooks: true}).Create(row).Error)
	}
	create(&model.ZTAPICatalogLock{ID: 1})
	create(&model.Channel{Id: 2, Name: "offline-recovery-channel", Key: "not-a-provider-key"})
	create(&model.ZTAPIModelPriceSource{ID: 6000, ModelConfigID: 600, Version: 1, BillingDimensions: `["a","b","c","d","e","f"]`})
	create(&model.ZTAPIModelPriceSource{ID: 6001, ModelConfigID: 601, Version: 1, BillingDimensions: `["a","b","c","d","e"]`})
	for i := range 33 {
		id, snap, price := 500+i, int64(1100+i), int64(6000)
		if i >= 24 {
			price++
		}
		name := fmt.Sprintf("fixture-%02d", i)
		create(&model.ZTAPIModelConfig{ID: id, SourceModel: name, PublicName: &name, Version: 1, Published: true, PublicationSnapshotID: snap})
		create(&model.ZTAPIModelPublicationSnapshot{ID: snap, ModelConfigID: id, ModelVersion: 1, PriceSourceID: price,
			PublicName: name, SourceModel: name, Protocol: model.ZTAPIProtocolOpenAICompatible, AllowedChannelIDs: `[2]`})
	}
	var originals []model.ZTAPIModelPublicationSnapshot
	for i, pin := range productionFullTierPublications {
		source := []string{"gpt-image-2", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst"}[i]
		alias := "zt-" + source
		if i == 0 {
			alias = "zt-gp-image-2"
		}
		price, err := model.BuildZTAPIYunxinImagePriceSource20261211(source, pin.ConfigID, 1)
		require.NoError(t, err)
		price.ID, price.Version = pin.PriceSourceID, 1
		create(&price)
		_, full, err := types.BuildZTAPIYunxinImageFullTierProtocol20261211(source)
		require.NoError(t, err)
		create(&model.ZTAPIModelConfig{ID: pin.ConfigID, SourceModel: source, PublicName: &alias, Version: pin.Version, Published: true, PublicationSnapshotID: pin.SnapshotID})
		old := model.ZTAPIModelPublicationSnapshot{ID: pin.SnapshotID, ModelVersion: pin.Version, PriceSourceID: pin.PriceSourceID,
			ModelConfigID: pin.ConfigID, SourceModel: source, PublicName: alias, AllowedChannelIDs: `[2]`, Protocol: model.ZTAPIProtocolOpenAICompatible,
			MediaPriceContractJSON: price.MediaPriceContractJSON, ImageProtocolContractJSON: full, VerificationIDs: `[42]`}
		create(&old)
		originals = append(originals, old)
	}
	pre, keys, err := model.ZTAPIReferralCatalogIdentity(ctx, db)
	require.NoError(t, err)
	require.Len(t, keys, 206)
	items, err := model.BuildZTAPIYunxinImagePriceGate20261211()
	require.NoError(t, err)
	gate := model.ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "offline recovery fixture", RequiredKeys: keys}
	for _, key := range keys {
		item, ok := items[key]
		if !ok {
			item = items["gpt-image-2/"+model.ZTAPIProtocolOpenAICompatible+"/channel:2/spec:text_input/text_input"]
			item.Key = key
		}
		gate.Items = append(gate.Items, item)
	}
	require.NoError(t, validateUnchangedGate(gate, keys))
	oldProof := model.ZTAPIReferralCostAttestation{Version: 1, CatalogSHA256: pre, VerifiedAt: staged.Add(-time.Hour).Unix(),
		ExpiresAt: now.Add(time.Hour).Unix(), FinanceCapability: "referral-v1", PlatformFeeKnown: true, PlatformFeeEvidence: "fixture", PriceGate: gate}
	oldRaw, err := encodeAttestation(oldProof)
	require.NoError(t, err)
	for i, old := range originals {
		_, protocol, err := types.BuildZTAPIYunxinImageMultiRefProtocol20261211(old.SourceModel)
		require.NoError(t, err)
		v := model.ZTAPIModelVerification{ModelConfigID: old.ModelConfigID, ChannelID: 2, OperatorID: o.operator,
			UsageReconciled: true, NonStreamingPassed: true, MediaResultValid: true, ImageProtocolContractJSON: protocol}
		create(&v)
		next := old
		next.ID, next.ModelVersion, next.CreatedAt, next.ImageProtocolContractJSON, next.VerificationIDs = int64(1721+i), old.ModelVersion+1, staged.Unix(), protocol, fmt.Sprintf("[%d]", v.ID)
		create(&next)
		require.NoError(t, db.Model(&model.ZTAPIModelConfig{}).Where("id = ?", old.ModelConfigID).
			UpdateColumns(map[string]any{"publication_snapshot_id": next.ID, "version": next.ModelVersion}).Error)
		create(&model.ZTAPIAuditEvent{Action: "model.yunxin_image_multiref_20261211", Version: next.ModelVersion, ModelConfigID: old.ModelConfigID,
			PublicName: next.PublicName, OperatorID: o.operator, CreatedAt: next.CreatedAt, Payload: common.MapToJsonStr(map[string]any{
				"old_snapshot_id": old.ID, "new_snapshot_id": next.ID, "price_source_id": next.PriceSourceID, "verification_id": v.ID,
				"supplier_proof_sha256": model.ZTAPIYunxinImageMultiRefEvidenceSHA20261211, "baseline_supplier_proof_sha256": model.ZTAPIYunxinImageFullTierEvidenceSHA20261211,
			})})
	}
	target, _, err := model.ZTAPIReferralCatalogIdentity(ctx, db)
	require.NoError(t, err)
	require.NotEqual(t, pre, target)
	result, err := readMultiRefAppends(db, o.operator)
	require.NoError(t, err)
	transition, final, err := attestationPhases(oldProof, target, staged)
	require.NoError(t, err)
	require.Less(t, transition.TransitionExpiresAt, now.Unix())
	dual, err := encodeAttestation(transition)
	require.NoError(t, err)
	sealed, err := encodeAttestation(final)
	require.NoError(t, err)
	plan := recoveryPlan{Version: 1, Source: o.source, Operator: o.operator, EvidenceSHA: model.ZTAPIYunxinImageMultiRefEvidenceSHA20261211,
		StagedAt: staged.Unix(), PreCatalogSHA: pre, TargetCatalogSHA: target, BaselineProofSHA: digestBytes(oldRaw),
		TransitionProofSHA: digestBytes(dual), SealedProofSHA: digestBytes(sealed), LastBaselineSnapshotID: 1720, Result: result}
	require.NoError(t, saveRecoveryPlan(recoveryPlanPath(o.attestation), plan))
	require.Error(t, saveRecoveryPlan(recoveryPlanPath(o.attestation), plan), "the pre-commit record is write-once")
	checkFailure := func(run options, payload []byte, code string) {
		t.Helper()
		require.NoError(t, os.WriteFile(o.attestation, payload, 0o600))
		_, err := sealCommitted(ctx, db, run, oldProof, oldRaw)
		require.ErrorContains(t, err, code)
		actual, err := os.ReadFile(o.attestation)
		require.NoError(t, err)
		require.Equal(t, payload, actual)
	}
	wrongSource := o
	wrongSource.source = strings.Repeat("b", 40)
	checkFailure(wrongSource, dual, "plan_not_verified")
	checkFailure(o, oldRaw, "seal_uncertain")
	tampered := transition
	tampered.TransitionExpiresAt++
	modified, err := encodeAttestation(tampered)
	require.NoError(t, err)
	checkFailure(o, modified, "seal_uncertain")
	require.NoError(t, db.Model(&model.ZTAPIModelConfig{}).Where("id = ?", 85).UpdateColumns(map[string]any{"publication_snapshot_id": 1718, "version": 31}).Error)
	checkFailure(o, dual, "target_catalog_not_committed")
	require.NoError(t, db.Model(&model.ZTAPIModelConfig{}).Where("id = ?", 85).UpdateColumns(map[string]any{"publication_snapshot_id": 1721, "version": 32}).Error)
	got, err := sealCommitted(ctx, db, o, oldProof, oldRaw)
	require.NoError(t, err)
	require.Equal(t, receipt{Action: "recover-seal", PreCatalogSHA: pre, TargetCatalogSHA: target, RequiredKeyCount: 206, PriceGateAllowed: true, Result: result}, got)
	active, err := os.ReadFile(o.attestation)
	require.NoError(t, err)
	require.Equal(t, sealed, active)
	again, err := sealCommitted(ctx, db, o, oldProof, oldRaw)
	require.NoError(t, err)
	require.Equal(t, got, again)
	var snapshots int64
	require.NoError(t, db.Model(&model.ZTAPIModelPublicationSnapshot{}).Count(&snapshots).Error)
	require.EqualValues(t, 39, snapshots)
}
