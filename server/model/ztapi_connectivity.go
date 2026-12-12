package model

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Connectivity belongs exclusively to response DTOs. Never add it to catalog,
// publication, pricing-policy or referral identity inputs.
type ZTAPIConnectivity struct {
	ConnectivityStatus    string `json:"connectivity_status"`
	ConnectivityUpdatedAt int64  `json:"connectivity_updated_at,omitempty"`
}

type ZTAPIConnectivityPricing struct {
	Pricing
	ZTAPIConnectivity
}

// The embedded catalog's MarshalJSON must not swallow the response-only fields.
type ZTAPIConnectivityCatalogItem struct {
	ZTAPIPublicCatalogItem
	ZTAPIConnectivity
}

func (item ZTAPIConnectivityCatalogItem) MarshalJSON() ([]byte, error) {
	encoded, err := common.Marshal(item.ZTAPIPublicCatalogItem)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := common.Unmarshal(encoded, &fields); err != nil {
		return nil, err
	}
	fields["connectivity_status"] = item.ConnectivityStatus
	if item.ConnectivityUpdatedAt != 0 {
		fields["connectivity_updated_at"] = item.ConnectivityUpdatedAt
	}
	return common.Marshal(fields)
}

type ztapiConnectivityCache struct {
	sync.Mutex
	db        *gorm.DB
	expiresAt time.Time
	values    map[string]ZTAPIConnectivity
}

var ztapiModelConnectivityCache ztapiConnectivityCache

func ztapiConnectivityCachedGreen(db *gorm.DB, name string) bool {
	cache := &ztapiModelConnectivityCache
	cache.Lock()
	defer cache.Unlock()
	return cache.db == db && time.Now().Before(cache.expiresAt) && cache.values[name].ConnectivityStatus == "green"
}

// ResetZTAPIConnectivityCache also allows deterministic tests without timers.
func ResetZTAPIConnectivityCache() {
	ztapiModelConnectivityCache.Lock()
	defer ztapiModelConnectivityCache.Unlock()
	ztapiModelConnectivityCache.db = nil
	ztapiModelConnectivityCache.values = nil
	ztapiModelConnectivityCache.expiresAt = time.Time{}
}

func (cache *ztapiConnectivityCache) snapshot(ctx context.Context, db *gorm.DB, now time.Time) map[string]ZTAPIConnectivity {
	// Serialize refreshes as well as reads: a cold concurrent burst runs one
	// bounded batch, never one batch per request. The map never escapes mutable.
	cache.Lock()
	defer cache.Unlock()
	if cache.db != db || !now.Before(cache.expiresAt) {
		cache.values = loadZTAPIConnectivity(ctx, db, now.Unix())
		cache.db = db
		cache.expiresAt = now.Add(15 * time.Second)
	}
	result := make(map[string]ZTAPIConnectivity, len(cache.values))
	for name, value := range cache.values {
		result[name] = value
	}
	return result
}

func connectivityFor(values map[string]ZTAPIConnectivity, name string) ZTAPIConnectivity {
	if value, ok := values[name]; ok {
		return value
	}
	return ZTAPIConnectivity{ConnectivityStatus: "gray"}
}

func ProjectZTAPIConnectivityPricing(ctx context.Context, pricing []Pricing) []ZTAPIConnectivityPricing {
	values := ztapiModelConnectivityCache.snapshot(ctx, DB, time.Now())
	result := make([]ZTAPIConnectivityPricing, 0, len(pricing))
	for _, item := range pricing {
		result = append(result, ZTAPIConnectivityPricing{item, connectivityFor(values, item.ModelName)})
	}
	return result
}

func ProjectZTAPIConnectivityCatalog(ctx context.Context, catalog []ZTAPIPublicCatalogItem) []ZTAPIConnectivityCatalogItem {
	values := ztapiModelConnectivityCache.snapshot(ctx, DB, time.Now())
	result := make([]ZTAPIConnectivityCatalogItem, 0, len(catalog))
	for _, item := range catalog {
		result = append(result, ZTAPIConnectivityCatalogItem{item, connectivityFor(values, item.ModelName)})
	}
	return result
}

// Nine batch reads at most, independent of model/channel count. Missing legacy
// tables or read errors leave unknown evidence gray; known red always wins.
// This projection has no migrations, writes, workers or upstream calls.
func loadZTAPIConnectivity(ctx context.Context, db *gorm.DB, now int64) map[string]ZTAPIConnectivity {
	result := map[string]ZTAPIConnectivity{}
	if db == nil {
		return result
	}
	db = db.WithContext(ctx)
	var configs []ZTAPIModelConfig
	if db.Where("published = ?", true).Find(&configs).Error != nil || len(configs) == 0 {
		return result
	}
	ids, snapshotIDs := make([]int, 0, len(configs)), make([]int64, 0, len(configs))
	for _, config := range configs {
		ids = append(ids, config.ID)
		snapshotIDs = append(snapshotIDs, config.PublicationSnapshotID)
	}
	var snapshots []ZTAPIModelPublicationSnapshot
	if db.Where("id IN ?", snapshotIDs).Find(&snapshots).Error != nil {
		return result
	}
	bySnapshot := map[int64]ZTAPIModelPublicationSnapshot{}
	channelIDs := []int{}
	sources := make([]string, 0, len(configs))
	for _, config := range configs {
		sources = append(sources, config.SourceModel)
	}
	for _, snapshot := range snapshots {
		bySnapshot[snapshot.ID] = snapshot
		channelIDs = append(channelIDs, snapshot.ChannelIDs()...)
	}
	channelQueryIDs := channelIDs
	if len(channelQueryIDs) == 0 {
		channelQueryIDs = []int{-1}
	}
	// Read only routing metadata, never channel keys or credentials.
	var channels []Channel
	channelsOK := db.Select("id", "status", "models", "group").Where("id IN ?", channelQueryIDs).Find(&channels).Error == nil
	byChannel := map[int]Channel{}
	for _, channel := range channels {
		byChannel[channel.Id] = channel
	}
	var abilities []Ability
	abilitiesOK := db.Where("enabled = ? AND model IN ? AND channel_id IN ?", true, sources, channelQueryIDs).Find(&abilities).Error == nil
	available := map[string]map[int]map[string]bool{}
	for _, ability := range abilities {
		if available[ability.Model] == nil {
			available[ability.Model] = map[int]map[string]bool{}
		}
		if available[ability.Model][ability.ChannelId] == nil {
			available[ability.Model][ability.ChannelId] = map[string]bool{}
		}
		available[ability.Model][ability.ChannelId][ability.Group] = true
	}
	var states []ZTAPIHealthState
	statesOK := db.Where("model_id IN ?", ids).Find(&states).Error == nil
	byState := map[int]ZTAPIHealthState{}
	for _, state := range states {
		byState[state.ModelID] = state
	}
	// Route rows are lazy and scoped to protocol, stream and credential. Their
	// presence cannot establish that every currently usable route is open.
	type incidentTime struct {
		ModelID  int
		OpenedAt int64
	}
	var incidents []incidentTime
	incidentsOK := db.Model(&ZTAPIHealthIncident{}).Select("model_id, MAX(opened_at) AS opened_at").
		Where("model_id IN ?", ids).Group("model_id").Scan(&incidents).Error == nil
	lastIncident := map[int]int64{}
	for _, incident := range incidents {
		lastIncident[incident.ModelID] = incident.OpenedAt
	}
	// Aggregate in SQL so traffic volume cannot inflate response memory usage.
	type success struct {
		ModelID       int
		ConfigVersion uint64
		Generation    uint64
		ChannelID     int
		CompletedAt   int64
	}
	var successes []success
	eventsOK := db.Model(&ZTAPIHealthEvent{}).
		Select("model_id, config_version, generation, channel_id, MAX(completed_at) AS completed_at").
		Where("(model_id IN ? OR channel_id IN ?) AND completed_at >= ? AND completed_at <= ? AND source = ? AND result = ? AND result_valid = ? AND stale_generation = ?",
			ids, channelQueryIDs, now-86400, now, "real", "success", true, false).
		Group("model_id, config_version, generation, channel_id").Scan(&successes).Error == nil
	bySuccess := map[int][]success{}
	channelLiveAt := map[int]int64{}
	for _, event := range successes {
		bySuccess[event.ModelID] = append(bySuccess[event.ModelID], event)
		if event.ChannelID > 0 && event.CompletedAt >= now-3600 {
			channelLiveAt[event.ChannelID] = max(channelLiveAt[event.ChannelID], event.CompletedAt)
		}
	}
	var verifications []ZTAPIModelVerification
	verificationsOK := db.Where("model_config_id IN ? AND verified_at <= ?", ids, now).
		Find(&verifications).Error == nil
	byVerification := map[int][]ZTAPIModelVerification{}
	for _, verification := range verifications {
		byVerification[verification.ModelConfigID] = append(byVerification[verification.ModelConfigID], verification)
	}
	type sampleRouteKey struct {
		source    string
		channelID int
	}
	var sampleRoutes []xcloudSampleRoute
	sampleRoutesOK := db.Where("channel_id IN ?", channelQueryIDs).Find(&sampleRoutes).Error == nil
	bySampleRoute := map[sampleRouteKey]xcloudSampleRoute{}
	if sampleRoutesOK {
		freshCutoff := now - int64(sampleWatchFreshness.Seconds())
		for _, sr := range sampleRoutes {
			bySampleRoute[sampleRouteKey{sr.SourceModel, sr.ChannelID}] = sr
			if sr.PausedSettlementID == 0 && sr.ObservedAt >= freshCutoff && sr.ObservedAt <= now {
				channelLiveAt[sr.ChannelID] = max(channelLiveAt[sr.ChannelID], sr.ObservedAt)
			}
		}
	}
	freshSampleCutoff := now - int64(sampleWatchFreshness.Seconds())
	for _, config := range configs {
		snapshot, ok := bySnapshot[config.PublicationSnapshotID]
		if !ok || snapshot.ModelConfigID != config.ID || snapshot.ModelVersion != config.Version ||
			snapshot.SourceModel != config.SourceModel || snapshot.Protocol != config.Protocol || snapshot.ProviderFamily != config.ProviderFamily {
			continue
		}
		value := ZTAPIConnectivity{ConnectivityStatus: "gray"}
		state, hasState := byState[config.ID]
		allowed := snapshot.ChannelIDs()
		ready := false
		readyChannels := map[int]bool{}
		var sampleFaultAt int64
		for _, id := range allowed {
			channel := byChannel[id]
			if channel.Status != common.ChannelStatusEnabled || !ztapiHealthChannelAllowsModel(channel, config.SourceModel) {
				continue
			}
			channelHasGroup := false
			for _, group := range snapshot.Groups() {
				if slices.Contains(channel.GetGroups(), group) && available[config.SourceModel][id][group] {
					channelHasGroup = true
					break
				}
			}
			if !channelHasGroup {
				continue
			}
			if sampleRoutesOK {
				if sr, tracked := bySampleRoute[sampleRouteKey{config.SourceModel, id}]; tracked {
					if sr.PausedSettlementID > 0 || (sr.ObservedAt > 0 && sr.ObservedAt < freshSampleCutoff) {
						sampleFaultAt = max(sampleFaultAt, max(sr.PausedAt, sr.ObservedAt))
						continue
					}
				}
			}
			ready = true
			readyChannels[id] = true
		}
		if (channelsOK && abilitiesOK && !ready) || (statesOK && hasState && state.Open) {
			value.ConnectivityStatus = "red"
			value.ConnectivityUpdatedAt = max(state.UpdatedAt, sampleFaultAt)
		} else if channelsOK && abilitiesOK && ready && statesOK && hasState && state.ConsecutiveFailures > 0 {
			value.ConnectivityStatus = "yellow"
			value.ConnectivityUpdatedAt = state.UpdatedAt
		} else if channelsOK && abilitiesOK && ready && statesOK && (!hasState || state.ConsecutiveFailures == 0) {
			var evidenceAt int64
			if eventsOK && hasState {
				for _, event := range bySuccess[config.ID] {
					if event.ConfigVersion == config.Version && event.Generation == state.Generation &&
						event.CompletedAt >= now-86400 && (!incidentsOK || event.CompletedAt >= lastIncident[config.ID]) {
						evidenceAt = max(evidenceAt, event.CompletedAt)
					}
				}
			}
			var standbyAt int64
			if verificationsOK && incidentsOK {
				for _, verification := range byVerification[config.ID] {
					if slices.Contains(allowed, verification.ChannelID) && verification.VerifiedAt >= lastIncident[config.ID] &&
						ztapiConnectivityVerificationPassed(config, verification) {
						if verification.VerifiedAt >= now-86400 {
							evidenceAt = max(evidenceAt, verification.VerifiedAt)
						} else if readyChannels[verification.ChannelID] && channelLiveAt[verification.ChannelID] > 0 {
							standbyAt = max(standbyAt, channelLiveAt[verification.ChannelID])
						}
					}
				}
			}
			if evidenceAt > 0 {
				value.ConnectivityStatus, value.ConnectivityUpdatedAt = "green", evidenceAt
			} else if standbyAt > 0 {
				value.ConnectivityStatus, value.ConnectivityUpdatedAt = "standby", standbyAt
			}
		}
		result[snapshot.PublicName] = value
	}
	return result
}

func ztapiConnectivityVerificationPassed(config ZTAPIModelConfig, v ZTAPIModelVerification) bool {
	if v.Protocol != config.Protocol || !v.NonStreamingPassed || (v.StreamingRequired && !v.StreamingPassed) ||
		!v.UsageReconciled || !v.InvalidKeyClassified || !v.InsufficientBalanceClassified || !v.RateLimitClassified || !v.TimeoutClassified {
		return false
	}
	switch ZTAPIModelModality(config.SourceModel) {
	case ZTAPIModalityImage:
		return v.Modality == ZTAPIModalityImage && !v.StreamingRequired && !v.StreamingPassed && v.MediaResultValid
	case ZTAPIModalityVideo:
		return v.Modality == ZTAPIModalityVideo && !v.StreamingRequired && !v.StreamingPassed && v.MediaResultValid && v.VideoCreatePassed && v.VideoFetchPassed &&
			v.VideoTerminalPassed && v.VideoRestartRecoveryPassed && v.VideoSettlementIdempotencePassed
	case ZTAPIModalityEmbedding:
		return v.Modality == ZTAPIModalityEmbedding && !v.StreamingRequired && !v.StreamingPassed && v.PromptTokens > 0 && v.TotalTokens == v.PromptTokens && v.CompletionTokens == 0
	default:
		return v.Modality == "" || v.Modality == ZTAPIModalityText
	}
}
