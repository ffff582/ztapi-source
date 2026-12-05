package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const connectivityNow int64 = 2_000_000_000

func TestZTAPIConnectivityPreservesImageWireShape(t *testing.T) {
	item := ZTAPIPublicCatalogItem{ModelName: "zt-image", InputPricePerMillion: "1", OutputPricePerMillion: "2", ImageSale: &types.ZTAPIImageSaleContract{}}
	base, err := common.Marshal(item)
	require.NoError(t, err)
	require.NotContains(t, string(base), "input_price_per_million")
	var expected map[string]any
	require.NoError(t, common.Unmarshal(base, &expected))
	expected["connectivity_status"] = "green"
	expected["connectivity_updated_at"] = connectivityNow
	want, err := common.Marshal(expected)
	require.NoError(t, err)
	got, err := common.Marshal(ZTAPIConnectivityCatalogItem{item, ZTAPIConnectivity{"green", connectivityNow}})
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(got))
}

func connectivityFixture(t *testing.T) (*gorm.DB, ZTAPIModelConfig) {
	t.Helper()
	db := setupZTAPIPublicCatalogTestDB(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}, &ZTAPIHealthState{}, &ZTAPIHealthIncident{}, &ZTAPIHealthRouteState{}, &ZTAPIHealthEvent{}, &ZTAPIModelVerification{}, &xcloudSampleRoute{}))
	config := seedZTAPIPublicCatalogRecord(t, db, "gpt-5.5", "zt-gpt-5.5", ZTAPIProviderOpenAI, ZTAPIProtocolOpenAICompatible,
		[]string{"input_tokens", "output_tokens"})
	for _, id := range []int{11, 13} {
		require.NoError(t, db.Create(&Channel{Id: id, Status: common.ChannelStatusEnabled, Models: config.SourceModel, Group: "default"}).Error)
		require.NoError(t, db.Create(&Ability{ChannelId: id, Model: config.SourceModel, Group: "default", Enabled: true}).Error)
	}
	require.NoError(t, db.Create(&ZTAPIHealthState{ModelID: config.ID, Generation: 3, UpdatedAt: connectivityNow - 7200}).Error)
	ResetZTAPIConnectivityCache()
	t.Cleanup(ResetZTAPIConnectivityCache)
	return db, config
}

func connectivitySuccess(config ZTAPIModelConfig) ZTAPIHealthEvent {
	return ZTAPIHealthEvent{ModelID: config.ID, ConfigVersion: config.Version, Generation: 3,
		ExecutionID: "real-success", CompletionSequence: 1, Source: "real", Result: "success", ResultValid: true, CompletedAt: connectivityNow - 60}
}

func connectivityVerification(config ZTAPIModelConfig) ZTAPIModelVerification {
	return ZTAPIModelVerification{ModelConfigID: config.ID, ChannelID: 11, Protocol: config.Protocol,
		NonStreamingPassed: true, StreamingRequired: true, StreamingPassed: true, UsageReconciled: true,
		InvalidKeyClassified: true, InsufficientBalanceClassified: true, RateLimitClassified: true, TimeoutClassified: true,
		VerifiedAt: connectivityNow - 60}
}

func TestZTAPIConnectivityPriorityAndEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		mutate func(*testing.T, *gorm.DB, ZTAPIModelConfig)
	}{
		{"ready without samples", "gray", func(*testing.T, *gorm.DB, ZTAPIModelConfig) {}},
		{"model breaker overrides success", "red", func(t *testing.T, db *gorm.DB, c ZTAPIModelConfig) {
			e := connectivitySuccess(c)
			require.NoError(t, db.Create(&e).Error)
			require.NoError(t, db.Model(&ZTAPIHealthState{}).Where("model_id = ?", c.ID).Update("open", true).Error)
		}},
		{"all channels disabled", "red", func(t *testing.T, db *gorm.DB, _ ZTAPIModelConfig) {
			require.NoError(t, db.Model(&Channel{}).Where("id IN ?", []int{11, 13}).Update("status", 2).Error)
		}},
		{"removed models with stale abilities", "red", func(t *testing.T, db *gorm.DB, _ ZTAPIModelConfig) {
			require.NoError(t, db.Model(&Channel{}).Where("id IN ?", []int{11, 13}).Update("models", "removed").Error)
		}},
		{"removed groups with stale abilities", "red", func(t *testing.T, db *gorm.DB, _ ZTAPIModelConfig) {
			require.NoError(t, db.Model(&Channel{}).Where("id IN ?", []int{11, 13}).Update("group", "other").Error)
		}},
		{"abilities disabled", "red", func(t *testing.T, db *gorm.DB, _ ZTAPIModelConfig) {
			require.NoError(t, db.Model(&Ability{}).Where("channel_id IN ?", []int{11, 13}).Update("enabled", false).Error)
		}},
		{"unapproved channel cannot rescue route", "red", func(t *testing.T, db *gorm.DB, c ZTAPIModelConfig) {
			require.NoError(t, db.Model(&Channel{}).Where("id IN ?", []int{11, 13}).Update("status", 2).Error)
			require.NoError(t, db.Create(&Channel{Id: 99, Models: c.SourceModel, Group: "default"}).Error)
			require.NoError(t, db.Create(&Ability{ChannelId: 99, Model: c.SourceModel, Group: "default", Enabled: true}).Error)
		}},
		{"one ready route remains", "gray", func(t *testing.T, db *gorm.DB, _ ZTAPIModelConfig) {
			require.NoError(t, db.Model(&Channel{}).Where("id = ?", 11).Update("status", 2).Error)
		}},
		{"lazy route rows cannot override model state", "green", func(t *testing.T, db *gorm.DB, c ZTAPIModelConfig) {
			v := connectivityVerification(c)
			require.NoError(t, db.Create(&v).Error)
			for _, id := range []int{11, 13} {
				require.NoError(t, db.Create(&ZTAPIHealthRouteState{ModelID: c.ID, ChannelID: id, Generation: 3, Open: true, UpdatedAt: (connectivityNow - 5) * 1000}).Error)
			}
		}},
		{"missing route is not all open", "gray", func(t *testing.T, db *gorm.DB, c ZTAPIModelConfig) {
			require.NoError(t, db.Create(&ZTAPIHealthRouteState{ModelID: c.ID, ChannelID: 11, Generation: 3, Open: true}).Error)
		}},
		{"old generation breakers ignored", "gray", func(t *testing.T, db *gorm.DB, c ZTAPIModelConfig) {
			for _, id := range []int{11, 13} {
				require.NoError(t, db.Create(&ZTAPIHealthRouteState{ModelID: c.ID, ChannelID: id, Generation: 2, Open: true}).Error)
			}
		}},
		{"one closed route variant prevents all open", "gray", func(t *testing.T, db *gorm.DB, c ZTAPIModelConfig) {
			for _, id := range []int{11, 13} {
				require.NoError(t, db.Create(&ZTAPIHealthRouteState{ModelID: c.ID, ChannelID: id, Generation: 3, Open: true}).Error)
			}
			require.NoError(t, db.Create(&ZTAPIHealthRouteState{ModelID: c.ID, ChannelID: 11, Generation: 3, Stream: true, Open: false}).Error)
		}},
		{"recent real success", "green", func(t *testing.T, db *gorm.DB, c ZTAPIModelConfig) {
			e := connectivitySuccess(c)
			require.NoError(t, db.Create(&e).Error)
		}},
		{"formal verification", "green", func(t *testing.T, db *gorm.DB, c ZTAPIModelConfig) {
			v := connectivityVerification(c)
			require.NoError(t, db.Create(&v).Error)
		}},
		{"ordinary success update keeps verification valid", "green", func(t *testing.T, db *gorm.DB, c ZTAPIModelConfig) {
			v := connectivityVerification(c)
			require.NoError(t, db.Create(&v).Error)
			require.NoError(t, db.Model(&ZTAPIHealthState{}).Where("model_id = ?", c.ID).Update("updated_at", connectivityNow-30).Error)
		}},
		{"subroute update does not expire verification", "green", func(t *testing.T, db *gorm.DB, c ZTAPIModelConfig) {
			v := connectivityVerification(c)
			require.NoError(t, db.Create(&v).Error)
			require.NoError(t, db.Create(&ZTAPIHealthRouteState{ModelID: c.ID, ChannelID: 11, Generation: 3, UpdatedAt: v.VerifiedAt*1000 + 1}).Error)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, config := connectivityFixture(t)
			tc.mutate(t, db, config)
			value := loadZTAPIConnectivity(t.Context(), db, connectivityNow)[config.PublicNameValue()]
			require.Equal(t, tc.status, value.ConnectivityStatus)
			if value.ConnectivityStatus == "green" {
				require.Equal(t, connectivityNow-60, value.ConnectivityUpdatedAt)
			}
		})
	}
}

func TestZTAPIConnectivitySuccessFilters(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*ZTAPIHealthEvent)
		status string
	}{
		{"24 hour inclusive", func(e *ZTAPIHealthEvent) { e.CompletedAt = connectivityNow - 86400 }, "green"},
		{"expired", func(e *ZTAPIHealthEvent) { e.CompletedAt = connectivityNow - 86401 }, "gray"},
		{"future", func(e *ZTAPIHealthEvent) { e.CompletedAt = connectivityNow + 1 }, "gray"},
		{"stale flag", func(e *ZTAPIHealthEvent) { e.StaleGeneration = true }, "gray"},
		{"old generation", func(e *ZTAPIHealthEvent) { e.Generation-- }, "gray"},
		{"old version", func(e *ZTAPIHealthEvent) { e.ConfigVersion-- }, "gray"},
		{"invalid result", func(e *ZTAPIHealthEvent) { e.ResultValid = false }, "gray"},
		{"failure", func(e *ZTAPIHealthEvent) { e.Result = "failure" }, "gray"},
		{"probe", func(e *ZTAPIHealthEvent) { e.Source = "probe" }, "gray"},
		{"acceptance event", func(e *ZTAPIHealthEvent) { e.Source = "acceptance" }, "gray"},
		{"diagnostic", func(e *ZTAPIHealthEvent) { e.Source = "diagnostic" }, "gray"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, config := connectivityFixture(t)
			e := connectivitySuccess(config)
			tc.mutate(&e)
			require.NoError(t, db.Create(&e).Error)
			require.Equal(t, tc.status, loadZTAPIConnectivity(t.Context(), db, connectivityNow)[config.PublicNameValue()].ConnectivityStatus)
		})
	}
}

func TestZTAPIConnectivityVerificationFilters(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*ZTAPIModelVerification)
	}{
		{"expired", func(v *ZTAPIModelVerification) { v.VerifiedAt = connectivityNow - 86401 }},
		{"future", func(v *ZTAPIModelVerification) { v.VerifiedAt = connectivityNow + 1 }},
		{"wrong channel", func(v *ZTAPIModelVerification) { v.ChannelID = 99 }},
		{"wrong protocol", func(v *ZTAPIModelVerification) { v.Protocol = "anthropic" }},
		{"nonstream failure", func(v *ZTAPIModelVerification) { v.NonStreamingPassed = false }},
		{"stream failure", func(v *ZTAPIModelVerification) { v.StreamingPassed = false }},
		{"usage unreconciled", func(v *ZTAPIModelVerification) { v.UsageReconciled = false }},
		{"unsafe classification", func(v *ZTAPIModelVerification) { v.RateLimitClassified = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, config := connectivityFixture(t)
			v := connectivityVerification(config)
			tc.mutate(&v)
			require.NoError(t, db.Create(&v).Error)
			require.Equal(t, "gray", loadZTAPIConnectivity(t.Context(), db, connectivityNow)[config.PublicNameValue()].ConnectivityStatus)
		})
	}
	t.Run("24 hour inclusive", func(t *testing.T) {
		db, c := connectivityFixture(t)
		require.NoError(t, db.Model(&ZTAPIHealthState{}).Where("model_id = ?", c.ID).Update("updated_at", connectivityNow-86400).Error)
		v := connectivityVerification(c)
		v.VerifiedAt = connectivityNow - 86400
		require.NoError(t, db.Create(&v).Error)
		require.Equal(t, "green", loadZTAPIConnectivity(t.Context(), db, connectivityNow)[c.PublicNameValue()].ConnectivityStatus)
	})
}

func TestZTAPIConnectivityLazySubrouteDoesNotKillModel(t *testing.T) {
	db, c := connectivityFixture(t)
	// This synthetic publication has one allowed channel with an observed
	// streaming/old-key failure; unobserved subroutes have no health rows.
	require.NoError(t, db.Session(&gorm.Session{SkipHooks: true}).Model(&ZTAPIModelPublicationSnapshot{}).
		Where("id = ?", c.PublicationSnapshotID).Update("allowed_channel_ids", `[11]`).Error)
	require.NoError(t, db.Create(&ZTAPIHealthRouteState{ModelID: c.ID, ChannelID: 11, Generation: 3,
		Stream: true, Protocol: "responses", CredentialVersion: "old-key", Open: true}).Error)
	e := connectivitySuccess(c)
	require.NoError(t, db.Create(&e).Error)
	require.Equal(t, "green", loadZTAPIConnectivity(t.Context(), db, connectivityNow)[c.PublicNameValue()].ConnectivityStatus)
}

func TestZTAPIConnectivityVerificationUsesIncidentNotOrdinarySuccessTime(t *testing.T) {
	db, c := connectivityFixture(t)
	v := connectivityVerification(c)
	v.VerifiedAt = connectivityNow - 5400
	require.NoError(t, db.Create(&v).Error)
	e := connectivitySuccess(c)
	e.CompletedAt = connectivityNow - 90000
	require.NoError(t, db.Create(&e).Error)
	require.NoError(t, db.Model(&ZTAPIHealthState{}).Where("model_id = ?", c.ID).Update("updated_at", e.CompletedAt).Error)
	status := func() string {
		return loadZTAPIConnectivity(t.Context(), db, connectivityNow)[c.PublicNameValue()].ConnectivityStatus
	}
	require.Equal(t, "green", status(), "90-minute-old acceptance remains valid after an early ordinary success")
	require.NoError(t, db.Create(&ZTAPIHealthIncident{ModelID: c.ID, Generation: 1, OpenedAt: v.VerifiedAt - 1}).Error)
	require.Equal(t, "green", status(), "an older incident cannot expire newer acceptance")
	require.NoError(t, db.Create(&ZTAPIHealthIncident{ModelID: c.ID, Generation: 2, OpenedAt: v.VerifiedAt + 1}).Error)
	require.Equal(t, "gray", status(), "the latest incident invalidates acceptance preceding it")
	v.ID, v.VerifiedAt = 0, v.VerifiedAt+1
	require.NoError(t, db.Create(&v).Error)
	require.Equal(t, "green", status(), "acceptance at or after the latest incident is valid")
}

func TestZTAPIConnectivityConsecutiveFailureShowsYellowAndSuppressesGreen(t *testing.T) {
	db, c := connectivityFixture(t)
	e, v := connectivitySuccess(c), connectivityVerification(c)
	require.NoError(t, db.Create(&e).Error)
	require.NoError(t, db.Create(&v).Error)
	require.NoError(t, db.Model(&ZTAPIHealthState{}).Where("model_id = ?", c.ID).Updates(map[string]any{"consecutive_failures": 1, "updated_at": connectivityNow - 15}).Error)
	got := loadZTAPIConnectivity(t.Context(), db, connectivityNow)[c.PublicNameValue()]
	require.Equal(t, "yellow", got.ConnectivityStatus)
	require.Equal(t, connectivityNow-15, got.ConnectivityUpdatedAt)
	require.NoError(t, db.Model(&ZTAPIHealthState{}).Where("model_id = ?", c.ID).Update("consecutive_failures", 0).Error)
	require.Equal(t, "green", loadZTAPIConnectivity(t.Context(), db, connectivityNow)[c.PublicNameValue()].ConnectivityStatus)
}

func TestZTAPIConnectivityStandbyAndXcloudSampleRouteStates(t *testing.T) {
	db, c := connectivityFixture(t)
	v := connectivityVerification(c)
	v.VerifiedAt = connectivityNow - 172800 // 48h ago: older than 24h direct green window
	require.NoError(t, db.Create(&v).Error)
	require.Equal(t, "gray", loadZTAPIConnectivity(t.Context(), db, connectivityNow)[c.PublicNameValue()].ConnectivityStatus,
		"older verification alone without 1h channel liveness stays gray")

	sibling := seedZTAPIPublicCatalogRecord(t, db, "gpt-5.5-mini", "zt-gpt-5.5-mini", ZTAPIProviderOpenAI, ZTAPIProtocolOpenAICompatible, []string{"input_tokens", "output_tokens"})
	require.NoError(t, db.Create(&Ability{ChannelId: 11, Model: sibling.SourceModel, Group: "default", Enabled: true}).Error)
	require.NoError(t, db.Model(&Channel{}).Where("id = ?", 11).Update("models", c.SourceModel+","+sibling.SourceModel).Error)
	siblingSuccess := ZTAPIHealthEvent{
		ModelID: sibling.ID, ConfigVersion: sibling.Version, Generation: 1, ChannelID: 11,
		ExecutionID: "sibling-channel-11-live", CompletionSequence: 1,
		Source: "real", Result: "success", ResultValid: true, CompletedAt: connectivityNow - 120,
	}
	require.NoError(t, db.Create(&siblingSuccess).Error)
	got := loadZTAPIConnectivity(t.Context(), db, connectivityNow)[c.PublicNameValue()]
	require.Equal(t, ZTAPIConnectivity{ConnectivityStatus: "standby", ConnectivityUpdatedAt: connectivityNow - 120}, got)

	// A direct success on c upgrades standby -> green immediately.
	direct := connectivitySuccess(c)
	direct.CompletedAt = connectivityNow - 30
	require.NoError(t, db.Create(&direct).Error)
	require.Equal(t, ZTAPIConnectivity{ConnectivityStatus: "green", ConnectivityUpdatedAt: connectivityNow - 30},
		loadZTAPIConnectivity(t.Context(), db, connectivityNow)[c.PublicNameValue()])

	// Paused or stale Xcloud sample route on all allowed channels forces red.
	for _, chID := range []int{11, 13} {
		require.NoError(t, db.Create(&xcloudSampleRoute{
			SourceModel: c.SourceModel, ChannelID: chID, ObservedAt: connectivityNow - 100,
			PausedSettlementID: 9001, PausedAt: connectivityNow - 10,
		}).Error)
	}
	red := loadZTAPIConnectivity(t.Context(), db, connectivityNow)[c.PublicNameValue()]
	require.Equal(t, "red", red.ConnectivityStatus)
	require.Equal(t, connectivityNow-10, red.ConnectivityUpdatedAt)
}

func primeConnectivityCache(db *gorm.DB, name, status string) time.Time {
	cache := &ztapiModelConnectivityCache
	cache.Lock()
	defer cache.Unlock()
	cache.db = db
	cache.expiresAt = time.Now().Add(15 * time.Second)
	cache.values = map[string]ZTAPIConnectivity{name: {ConnectivityStatus: status}}
	return cache.expiresAt
}

func TestZTAPIConnectivityOutcomeInvalidationAfterCommitOnly(t *testing.T) {
	s, c, _ := healthFixture(t)
	t.Cleanup(ResetZTAPIConnectivityCache)
	ticket := healthAdmit(t, s, c, "connectivity-first-real-success")
	outcome := healthRouteOutcome(t, "success", "complete", "chat", 11)
	outcome.ResultValid = true
	healthAdmitOutcome(t, s, ticket, outcome)
	deadline := primeConnectivityCache(s.DB, c.PublicNameValue(), "gray")
	rollback := errors.New("synthetic rollback")
	s.transactionFn = func(_ context.Context, fn func(*gorm.DB) error) error {
		return s.DB.Transaction(func(tx *gorm.DB) error {
			if err := fn(tx); err != nil {
				return err
			}
			return rollback
		})
	}
	require.ErrorIs(t, s.RecordOutcome(t.Context(), ticket, outcome), rollback)
	require.Equal(t, deadline, ztapiModelConnectivityCache.expiresAt)
	s.transactionFn = nil
	require.NoError(t, s.RecordOutcome(t.Context(), ticket, outcome))
	require.Nil(t, ztapiModelConnectivityCache.values, "first valid success clears cached gray after commit")
	deadline = primeConnectivityCache(s.DB, c.PublicNameValue(), "green")
	require.NoError(t, s.RecordOutcome(t.Context(), ticket, outcome))
	require.Equal(t, deadline, ztapiModelConnectivityCache.expiresAt, "duplicate completion keeps the cache")
	next := healthAdmit(t, s, c, "connectivity-ordinary-success")
	healthAdmitOutcome(t, s, next, outcome)
	require.NoError(t, s.RecordOutcome(t.Context(), next, outcome))
	require.Equal(t, deadline, ztapiModelConnectivityCache.expiresAt, "ordinary successful traffic keeps green cache")
	for i := 0; i < 2; i++ {
		failed := healthAdmit(t, s, c, fmt.Sprintf("connectivity-diagnostic-failure-%d", i))
		primeConnectivityCache(s.DB, c.PublicNameValue(), "green")
		healthRecord(t, s, failed, "failure")
		require.Nil(t, ztapiModelConnectivityCache.values, "failure observation and trip clear cached green")
	}
	primeConnectivityCache(s.DB, c.PublicNameValue(), "red")
	require.NoError(t, s.ManualRecover(t.Context(), c.ID, 1, 7, "synthetic acceptance evidence"))
	require.Nil(t, ztapiModelConnectivityCache.values, "manual recovery uses the committed catalog invalidation path")
}

func TestZTAPIConnectivityRouteMutationInvalidatesCache(t *testing.T) {
	db, c := connectivityFixture(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIAuditEvent{}))
	var channel Channel
	require.NoError(t, db.First(&channel, 11).Error)
	channel.Status = common.ChannelStatusManuallyDisabled
	primeConnectivityCache(db, c.PublicNameValue(), "green")
	require.NoError(t, saveChannelStatusAndReconcile(&channel, true))
	require.Nil(t, ztapiModelConnectivityCache.values)
}

func TestZTAPIConnectivityVerifiedModelTripInvalidatesCache(t *testing.T) {
	s, now, enterprise, pool := verificationAggregateFixture(t)
	t.Cleanup(ResetZTAPIConnectivityCache)
	completeVerificationFailure(t, s, pool, 9901, now)
	deadline := primeConnectivityCache(s.DB, "zt-aggregate-model", "green")
	completeVerificationFailure(t, s, pool, 9902, now.Add(6*time.Minute))
	require.Equal(t, deadline, ztapiModelConnectivityCache.expiresAt, "one subroute opening cannot invalidate global status")
	completeVerificationFailure(t, s, enterprise, 9903, now.Add(12*time.Minute))
	completeVerificationFailure(t, s, enterprise, 9904, now.Add(18*time.Minute))
	require.Nil(t, ztapiModelConnectivityCache.values, "formal model-level trip clears the cache")
}

func TestZTAPIConnectivityLatestEvidenceAndImmutablePublication(t *testing.T) {
	db, c := connectivityFixture(t)
	for i, age := range []int64{90, 60} {
		e := connectivitySuccess(c)
		e.ExecutionID = fmt.Sprintf("success-%d", i)
		e.CompletionSequence = uint64(i + 1)
		e.CompletedAt = connectivityNow - age
		require.NoError(t, db.Create(&e).Error)
	}
	v := connectivityVerification(c)
	v.VerifiedAt = connectivityNow - 30
	require.NoError(t, db.Create(&v).Error)
	value := loadZTAPIConnectivity(t.Context(), db, connectivityNow)[c.PublicNameValue()]
	require.Equal(t, ZTAPIConnectivity{"green", connectivityNow - 30}, value)
	// A configuration edit cannot inherit the old snapshot's green evidence.
	require.NoError(t, db.Model(&ZTAPIModelConfig{}).Where("id = ?", c.ID).Update("version", c.Version+1).Error)
	require.Equal(t, "gray", connectivityFor(loadZTAPIConnectivity(t.Context(), db, connectivityNow), c.PublicNameValue()).ConnectivityStatus)
}

func TestZTAPIConnectivityVerificationModalities(t *testing.T) {
	for _, tc := range []struct {
		source, modality string
	}{
		{"gpt-5.5", ZTAPIModalityText},
		{"gpt-image-2", ZTAPIModalityImage},
		{"doubao-seedance-2.0", ZTAPIModalityVideo},
		{"text-embedding-3-small", ZTAPIModalityEmbedding},
	} {
		t.Run(tc.modality, func(t *testing.T) {
			c := ZTAPIModelConfig{SourceModel: tc.source, Protocol: ZTAPIProtocolOpenAICompatible}
			require.Equal(t, tc.modality, ZTAPIModelModality(tc.source))
			v := connectivityVerification(c)
			v.Modality = tc.modality
			v.StreamingRequired, v.StreamingPassed = false, false
			v.MediaResultValid = true
			v.VideoCreatePassed, v.VideoFetchPassed, v.VideoTerminalPassed = true, true, true
			v.VideoRestartRecoveryPassed, v.VideoSettlementIdempotencePassed = true, true
			v.PromptTokens, v.TotalTokens = 10, 10
			require.True(t, ztapiConnectivityVerificationPassed(c, v))
			switch tc.modality {
			case ZTAPIModalityImage:
				v.MediaResultValid = false
			case ZTAPIModalityVideo:
				v.VideoTerminalPassed = false
			case ZTAPIModalityEmbedding:
				v.CompletionTokens = 1
			default:
				v.NonStreamingPassed = false
			}
			require.False(t, ztapiConnectivityVerificationPassed(c, v))
		})
	}
}

type connectivityQueryLogger struct {
	logger.Interface
	queries atomic.Int64
}

func (l *connectivityQueryLogger) Trace(context.Context, time.Time, func() (string, int64), error) {
	l.queries.Add(1)
}

func TestZTAPIConnectivityCacheBatchTTLAndConcurrency(t *testing.T) {
	db, config := connectivityFixture(t)
	for i := 0; i < 12; i++ {
		seedZTAPIPublicCatalogRecord(t, db, fmt.Sprintf("source-%d", i), fmt.Sprintf("public-%d", i), ZTAPIProviderOpenAI, ZTAPIProtocolOpenAICompatible, []string{"input_tokens", "output_tokens"})
	}
	log := &connectivityQueryLogger{Interface: logger.Default}
	db = db.Session(&gorm.Session{Logger: log})
	cache := &ztapiConnectivityCache{}
	now := time.Unix(connectivityNow, 0)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			values := cache.snapshot(context.Background(), db, now)
			// Mutating this copy must neither race nor poison other callers.
			values[config.PublicNameValue()] = ZTAPIConnectivity{ConnectivityStatus: "red"}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 9, log.queries.Load(), "one batch regardless of model or concurrent caller count")
	require.Equal(t, "gray", cache.snapshot(t.Context(), db, now.Add(14*time.Second))[config.PublicNameValue()].ConnectivityStatus)
	require.EqualValues(t, 9, log.queries.Load())
	require.NoError(t, db.Model(&ZTAPIHealthState{}).Where("model_id = ?", config.ID).Update("open", true).Error)
	log.queries.Store(0)
	require.Equal(t, "red", cache.snapshot(t.Context(), db, now.Add(15*time.Second))[config.PublicNameValue()].ConnectivityStatus)
	require.EqualValues(t, 9, log.queries.Load())
	ztapiModelConnectivityCache.snapshot(t.Context(), db, now)
	ResetZTAPIConnectivityCache()
	require.Zero(t, ztapiModelConnectivityCache.expiresAt)
	require.Nil(t, ztapiModelConnectivityCache.values)
}

func TestZTAPIConnectivityMissingSchemaAndNoWrites(t *testing.T) {
	require.Empty(t, loadZTAPIConnectivity(t.Context(), nil, connectivityNow))
	for _, table := range []string{"ztapi_health_states", "ztapi_health_incidents", "ztapi_health_events", "ztapi_model_verifications", "ztapi_xcloud_sample_routes", "abilities", "channels"} {
		t.Run(table, func(t *testing.T) {
			db, config := connectivityFixture(t)
			require.NoError(t, db.Migrator().DropTable(table))
			require.Equal(t, "gray", loadZTAPIConnectivity(t.Context(), db, connectivityNow)[config.PublicNameValue()].ConnectivityStatus)
		})
	}
	t.Run("read only", func(t *testing.T) {
		db, _ := connectivityFixture(t)
		var writes atomic.Int64
		for _, callback := range []func(string, func(*gorm.DB)) error{db.Callback().Create().Before("gorm:create").Register, db.Callback().Update().Before("gorm:update").Register, db.Callback().Delete().Before("gorm:delete").Register} {
			require.NoError(t, callback("connectivity-no-writes", func(*gorm.DB) { writes.Add(1) }))
		}
		loadZTAPIConnectivity(t.Context(), db, connectivityNow)
		require.Zero(t, writes.Load())
	})
}

func TestZTAPIConnectivityResponseOnlyAndReferralHashUnchanged(t *testing.T) {
	db := referralReadinessCatalog(t)
	require.NoError(t, db.AutoMigrate(&Ability{}, &ZTAPIHealthState{}, &ZTAPIHealthIncident{}, &ZTAPIHealthRouteState{}, &ZTAPIHealthEvent{}, &ZTAPIModelVerification{}))
	before, keys, err := ZTAPIReferralCatalogIdentity(t.Context(), db)
	require.NoError(t, err)
	var config ZTAPIModelConfig
	require.NoError(t, db.First(&config).Error)
	for _, id := range []int{11, 13} {
		require.NoError(t, db.Create(&Ability{ChannelId: id, Model: config.SourceModel, Group: "default", Enabled: true}).Error)
	}
	previous := DB
	DB = db
	t.Cleanup(func() { DB = previous; ResetZTAPIConnectivityCache() })
	for _, status := range []string{"gray", "standby", "green", "yellow", "red"} {
		now := time.Now().Unix()
		require.NoError(t, db.Save(&ZTAPIHealthState{
			ModelID:             config.ID,
			Generation:          3,
			Open:                status == "red",
			ConsecutiveFailures: map[bool]int64{true: 1}[status == "yellow"],
			UpdatedAt:           now - 120,
		}).Error)
		if status == "standby" {
			v := connectivityVerification(config)
			v.ChannelID = 11
			v.VerifiedAt = now - 172800
			require.NoError(t, db.Create(&v).Error)
			require.NoError(t, db.AutoMigrate(&xcloudSampleRoute{}))
			require.NoError(t, db.Save(&xcloudSampleRoute{SourceModel: config.SourceModel, ChannelID: 11, ObservedAt: now - 30}).Error)
		}
		if status == "green" {
			event := connectivitySuccess(config)
			event.CompletedAt = now - 60
			require.NoError(t, db.Create(&event).Error)
		}
		ResetZTAPIConnectivityCache()
		pricing := []Pricing{{ModelName: config.PublicNameValue(), ModelRatio: 1.25}}
		catalog := []ZTAPIPublicCatalogItem{{ModelName: config.PublicNameValue()}}
		for _, response := range []any{ProjectZTAPIConnectivityPricing(t.Context(), pricing), ProjectZTAPIConnectivityCatalog(t.Context(), catalog)} {
			encoded, marshalErr := common.Marshal(response)
			require.NoError(t, marshalErr)
			require.Contains(t, string(encoded), `"connectivity_status":"`+status+`"`)
			for _, forbidden := range []string{"channel_id", "Xcloud", "Yunxin", "consecutive_failures", "request_id", "provider_error_code"} {
				require.NotContains(t, string(encoded), forbidden)
			}
		}
		require.Equal(t, 1.25, pricing[0].ModelRatio)
		after, afterKeys, identityErr := ZTAPIReferralCatalogIdentity(t.Context(), db)
		require.NoError(t, identityErr)
		require.Equal(t, before, after)
		require.Equal(t, keys, afterKeys)
		for _, raw := range []any{pricing, catalog} {
			encoded, marshalErr := common.Marshal(raw)
			require.NoError(t, marshalErr)
			require.NotContains(t, string(encoded), "connectivity_")
		}
	}
}
