package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestXcloudSampleAdmissionReplaysSelectedModel(t *testing.T) {
	// Totals from the independent R54 replay, not a weighted admission test.
	cases := []struct {
		name        string
		count       int
		cash, quota int64
	}{
		{"claude-haiku-5-5", 4, 953, 609},
		{"claude-sonnet-5-5", 5, 31917, 20313},
		{"claude-fable-5-2", 5, 128714, 81912},
		{"gpt-6.1-terra", 3, 1600, 1020},
		{"gpt-6.2-astra", 3, 53242, 33883},
		{"gpt-6.2-sol", 3, 4630, 2947},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, parent := guardParent(t, tc.name)
			channel := r54CandidateScopes[tc.name].channel
			source, err := BuildZTAPITokenQuotaGuardSourceV1(c, parent, channel, 9)
			require.NoError(t, err)
			source.ID = parent.ID + 1
			report, err := evaluateXcloudSamplePricing(&source, channel)
			require.NoError(t, err)
			expected, err := expectedXcloudSamplePricing(tc.name, channel)
			require.NoError(t, err)
			require.Zero(t, expected.SourceID)
			require.Zero(t, expected.VerificationID)
			require.Equal(t, source.ID, report.SourceID)
			expected.SourceID = source.ID
			require.Equal(t, expected, report)
			require.Equal(t, "r54_sample_pricing", report.Basis)
			require.Equal(t, source.SourceDocumentChecksum, report.QuoteSHA256)
			require.Equal(t, tc.name, report.SourceModel)
			require.Len(t, report.Orders, tc.count)
			var cash, quota int64
			seen := map[string]bool{}
			for _, order := range report.Orders {
				require.Len(t, order.ReceiptSHA256, 64)
				require.False(t, seen[order.ReceiptSHA256])
				seen[order.ReceiptSHA256] = true
				require.GreaterOrEqual(t, 22*order.CandidateQuota, 14*order.ObservedCashMicroU)
				cash += order.ObservedCashMicroU
				quota += order.CandidateQuota
			}
			require.Equal(t, tc.cash, cash)
			require.Equal(t, tc.quota, quota)
			_, err = evaluateXcloudSamplePricing(&source, channel+1)
			require.Error(t, err)
			_, err = evaluateXcloudSamplePricing(&parent, channel)
			require.Error(t, err, "unrounded parent cannot borrow its successor's replay")
		})
	}
}

func setupSampleAdmission(t *testing.T, name string) (xcloudCostFixture20261128, ZTAPIXcloudPublish20261128) {
	t.Helper()
	f := setupXcloudCost20261128(t, "gpt-6-astra", "gpt-plus", 7)
	c, parent := guardParent(t, name)
	ch := r54CandidateScopes[name].channel
	if ch != 7 {
		channel := f.f.channel
		base := "https://www.xcloudtoken.com"
		channel.Id, channel.BaseURL, channel.Models = ch, &base, "unrelated-model"
		require.NoError(t, f.f.db.Create(&channel).Error)
	}
	preview, err := BuildZTAPIModelPricePreview(&parent)
	require.NoError(t, err)
	require.NoError(t, applyZTAPICommercialPreview(&c, preview))
	require.NoError(t, f.f.db.Create(&c).Error)
	require.NoError(t, f.f.db.Create(&parent).Error)
	stage, err := StageZTAPIXcloud20261128(9, ZTAPIXcloudStage20261128{ConfigID: c.ID, Version: c.Version, SourceID: parent.ID, SourceModel: c.SourceModel,
		Group: parent.SpendTier, ChannelID: ch, OrderRounding: types.ZTAPIOrderRoundingTokenQuotaGuardV1}, []string{c.SourceModel}, time.Now())
	require.NoError(t, err)
	v := f.f.verification
	v.ID, v.ModelConfigID, v.ChannelID, v.Protocol, v.VerifiedAt = 0, c.ID, ch, c.Protocol, common.GetTimestamp()
	require.NoError(t, f.f.db.Create(&v).Error)
	req := ZTAPIXcloudPublish20261128{ConfigID: c.ID, Version: stage.Config.Version, SourceID: stage.Source.ID, VerificationID: v.ID}
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(f.f.db))
	return f, req
}

func TestXcloudSampleAdmissionPublication(t *testing.T) {
	for _, mode := range []string{"missing", "stale", "missing_credential", "paused", "other_route", "wrong_verification", "older_than_source", "strict_entry", "ready_without_strict"} {
		t.Run(mode, func(t *testing.T) {
			f, req := setupSampleAdmission(t, "gpt-6.2-sol")
			route := xcloudSampleRoute{SourceModel: "gpt-6.2-sol", ChannelID: 7, ObservedAt: common.GetTimestamp(), CredentialSHA256: sampleTestCredential}
			switch mode {
			case "stale":
				route.ObservedAt -= 86400
			case "missing_credential":
				route.CredentialSHA256 = ""
			case "paused":
				route.PausedSettlementID = 123
			case "other_route":
				route.SourceModel = "gpt-6.2-astra"
			case "wrong_verification":
				req.VerificationID = f.req.VerificationID
			case "older_than_source":
				require.NoError(t, f.f.db.Model(&ZTAPIModelVerification{}).Where("id = ?", req.VerificationID).Update("verified_at", common.GetTimestamp()-3600).Error)
			}
			if mode != "missing" {
				require.NoError(t, f.f.db.Create(&route).Error)
			}
			called := false
			install := f.install(t)
			installer := func(old, next ZTAPIReferralCostAttestation) error {
				called = true
				return install(old, next)
			}
			var snap *ZTAPIModelPublicationSnapshot
			var err error
			if mode == "strict_entry" {
				snap, err = ApplyZTAPIXcloudPublicationWithCost20261128(t.Context(), 9, req, nil, installer)
				require.ErrorContains(t, err, "whole-order")
			} else {
				snap, err = ApplyZTAPIXcloudPublicationWithSamples20261130(t.Context(), 9, req, installer)
			}
			var events []ZTAPIAuditEvent
			require.NoError(t, f.f.db.Where("model_config_id = ? AND action = ?", req.ConfigID, "model.xcloud_r54_sample_review").Find(&events).Error)
			if mode == "ready_without_strict" {
				require.NoError(t, err)
				require.NotNil(t, snap)
				require.True(t, called)
				require.Len(t, events, 1)
				var report ZTAPIXcloudSampleAdmission
				require.NoError(t, common.UnmarshalJsonStr(events[0].Payload, &report))
				require.Equal(t, req.VerificationID, report.VerificationID)
				require.Equal(t, req.SourceID, report.SourceID)
				require.Equal(t, "not_verified_by_samples", report.ExtraFeeBasis)
				require.Len(t, report.Orders, 3)
				proof, err := readZTAPIReferralCostAttestation(f.file, time.Now())
				require.NoError(t, err)
				require.Equal(t, f.proof.PriceGate, proof.PriceGate)
				var target int
				for _, item := range proof.TransitionPriceGate.Items {
					if !strings.HasPrefix(item.Key, "gpt-6.2-sol/openai_compatible/channel:7/tier:1/") {
						require.Contains(t, f.proof.PriceGate.Items, item)
						continue
					}
					target++
					require.NotEmpty(t, item.CustomerRevenue)
					require.Equal(t, ZTAPIReferralPriceGateItem{Key: item.Key, CustomerRevenue: item.CustomerRevenue, SampleAdmission: &report}, item)
				}
				require.Len(t, report.Rates, target)
				require.Len(t, proof.TransitionPriceGate.Items, target+len(f.proof.PriceGate.Items))
				return
			}
			require.Error(t, err)
			if mode == "missing" || mode == "stale" || mode == "missing_credential" || mode == "paused" || mode == "other_route" {
				require.ErrorIs(t, err, ErrXcloudSampleRouteUnavailable)
			}
			require.False(t, called)
			require.Nil(t, snap)
			require.Empty(t, events)
			var config ZTAPIModelConfig
			require.NoError(t, f.f.db.First(&config, req.ConfigID).Error)
			require.False(t, config.Published)
			var routes []xcloudSampleRoute
			require.NoError(t, f.f.db.Find(&routes).Error)
			if mode == "missing" {
				require.Empty(t, routes)
			} else {
				require.Equal(t, []xcloudSampleRoute{route}, routes)
			}
		})
	}
}

func TestXcloudSampleAdmissionBoundToFrozenTariff(t *testing.T) {
	c, parent := guardParent(t, "gpt-6.2-sol")
	s, err := BuildZTAPITokenQuotaGuardSourceV1(c, parent, 7, 9)
	require.NoError(t, err)
	s.ID = parent.ID + 1
	var rules []ztapiABFrozenSaleRule
	require.NoError(t, common.UnmarshalJsonStr(s.TokenPriceRulesJSON, &rules))
	rules[0].Sale[ZTAPIBillingDimensionInputTokens] = "999"
	raw, err := common.Marshal(rules)
	require.NoError(t, err)
	s.TokenPriceRulesJSON = string(raw)
	_, err = ztapiXcloudRules20261128(&s)
	require.NoError(t, err, "the higher tariff satisfies the generic floor")
	_, err = evaluateXcloudSamplePricing(&s, 7)
	require.ErrorContains(t, err, "staged tariff differs")
	_, err = expectedXcloudSamplePricing("gpt-6-astra", 7)
	require.Error(t, err)
}

func TestXcloudSampleAdmissionTransitionRollback(t *testing.T) {
	for _, mode := range []string{"install_failure", "watch_expired_at_commit", "tampered_sample"} {
		t.Run(mode, func(t *testing.T) {
			f, req := setupSampleAdmission(t, "gpt-6.2-sol")
			route := xcloudSampleRoute{SourceModel: "gpt-6.2-sol", ChannelID: 7, ObservedAt: common.GetTimestamp(), CredentialSHA256: sampleTestCredential}
			require.NoError(t, f.f.db.Create(&route).Error)
			if mode == "watch_expired_at_commit" {
				require.NoError(t, f.f.db.Callback().Create().After("gorm:create").Register("test:r54-watermark", func(tx *gorm.DB) {
					event, ok := tx.Statement.Dest.(*ZTAPIAuditEvent)
					if ok && event.Action == "model.xcloud_r54_sample_review" {
						require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Model(&route).Update("observed_at", route.ObservedAt-86400).Error)
					}
				}))
			}
			install := f.install(t)
			called := false
			denied := errors.New("installer denied")
			snap, err := ApplyZTAPIXcloudPublicationWithSamples20261130(t.Context(), 9, req, func(old, next ZTAPIReferralCostAttestation) error {
				called = true
				if mode == "install_failure" {
					return denied
				}
				if mode == "tampered_sample" {
					for _, item := range next.TransitionPriceGate.Items {
						if item.SampleAdmission != nil {
							item.SampleAdmission.Orders[0].CandidateQuota++
							break
						}
					}
				}
				return install(old, next)
			})
			require.True(t, called)
			require.Nil(t, snap)
			switch mode {
			case "install_failure":
				require.ErrorIs(t, err, denied)
			case "watch_expired_at_commit":
				require.ErrorIs(t, err, ErrXcloudSampleRouteUnavailable)
			case "tampered_sample":
				require.ErrorContains(t, err, "readback")
			}
			input, blockers, err := ProductionZTAPIReferralReadiness(t.Context(), f.f.db, time.Now())
			require.NoError(t, err)
			require.Empty(t, blockers)
			require.Equal(t, f.proof.PriceGate, input.PriceGate, "rolled-back catalog must still select its original proof")
			var config ZTAPIModelConfig
			require.NoError(t, f.f.db.First(&config, req.ConfigID).Error)
			require.False(t, config.Published)
			var count int64
			require.NoError(t, f.f.db.Model(&ZTAPIAuditEvent{}).Where("model_config_id = ? AND action = ?", req.ConfigID, "model.xcloud_r54_sample_review").Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func TestXcloudSampleAdmissionPublishesAuthorizedRoutes(t *testing.T) {
	for _, name := range []string{"claude-haiku-5-5", "claude-sonnet-5-5", "claude-fable-5-2", "gpt-6.1-terra", "gpt-6.2-astra"} {
		t.Run(name, func(t *testing.T) {
			f, req := setupSampleAdmission(t, name)
			ch := r54CandidateScopes[name].channel
			require.NoError(t, f.f.db.Create(&xcloudSampleRoute{SourceModel: name, ChannelID: ch, ObservedAt: common.GetTimestamp(), CredentialSHA256: sampleTestCredential}).Error)
			snap, err := ApplyZTAPIXcloudPublicationWithSamples20261130(t.Context(), 9, req, f.install(t))
			require.NoError(t, err)
			require.Equal(t, name, snap.SourceModel)
			require.Equal(t, []int{ch}, snap.ChannelIDs())
		})
	}
}
