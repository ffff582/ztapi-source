package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	ztapiModelPriceStorageScale int32 = 8

	ZTAPIPublicationBlockerDiscoveryStale             = "discovery_missing_or_stale"
	ZTAPIPublicationBlockerIdentityMissing            = "identity_missing"
	ZTAPIPublicationBlockerIdentityInvalid            = "identity_invalid"
	ZTAPIPublicationBlockerRouteUnavailable           = "route_unavailable"
	ZTAPIPublicationBlockerNonStreaming               = "verification_non_streaming_failed"
	ZTAPIPublicationBlockerStreaming                  = "verification_streaming_missing"
	ZTAPIPublicationBlockerUsage                      = "verification_usage_unreconciled"
	ZTAPIPublicationBlockerErrorClassification        = "verification_error_classification_unsafe"
	ZTAPIPublicationBlockerPriceMissing               = "price_source_missing"
	ZTAPIPublicationBlockerPriceIncomplete            = "price_dimension_incomplete"
	ZTAPIPublicationBlockerEnterprisePrice            = "enterprise_price_basis_missing"
	ZTAPIPublicationBlockerAliasConflict              = "alias_conflict"
	ZTAPIPublicationBlockerGroupsMissing              = "groups_missing"
	ZTAPIPublicationBlockerHealthCircuitOpen          = "health_circuit_open"
	ZTAPIPublicationBlockerImageProtocol              = "verification_image_protocol_missing_or_invalid"
	ZTAPIPublicationBlockerVideoProtocol              = "verification_video_protocol_missing_or_invalid"
	ZTAPIPublicationBlockerMediaResult                = "verification_media_result_invalid"
	ZTAPIPublicationBlockerVideoCreate                = "verification_video_create_failed"
	ZTAPIPublicationBlockerVideoFetch                 = "verification_video_fetch_failed"
	ZTAPIPublicationBlockerVideoTerminal              = "verification_video_terminal_failed"
	ZTAPIPublicationBlockerVideoRestartRecovery       = "verification_video_restart_recovery_failed"
	ZTAPIPublicationBlockerVideoSettlementIdempotence = "verification_video_settlement_idempotence_failed"
)

func ztapiStoredPriceMatchesPreview(stored float64, rawPreview string) bool {
	preview, err := decimal.NewFromString(strings.TrimSpace(rawPreview))
	if err != nil {
		return false
	}
	return decimal.NewFromFloat(stored).Round(ztapiModelPriceStorageScale).
		Equal(preview.Round(ztapiModelPriceStorageScale))
}

var ztapiPublicationEvidenceMaxAge = 24 * time.Hour

type ztapiPublicationEvidence struct {
	AllowedChannelIDs             []int
	XcloudCostSourceID            int64
	VerificationIDs               []int64
	PriceSourceID                 int64
	IdentityUpdatedAt             int64
	ImageProtocolContractJSON     string
	VideoProtocolContractJSON     string
	CacheWritePricingMode         string
	PreviousPublicationSnapshotID int64
}

type ZTAPIPublicationBlockedError struct {
	Blockers []string
}

func (err *ZTAPIPublicationBlockedError) Error() string {
	return fmt.Sprintf("ZTAPI model publication blocked: %v", err.Blockers)
}

func appendZTAPIBlocker(blockers []string, blocker string) []string {
	for _, existing := range blockers {
		if existing == blocker {
			return blockers
		}
	}
	return append(blockers, blocker)
}

func ztapiChannelTypeSupportsProtocol(channelType int, protocol string) bool {
	switch protocol {
	case ZTAPIProtocolOpenAICompatible:
		return channelType == constant.ChannelTypeOpenAI
	case ZTAPIProtocolAnthropic:
		return channelType == constant.ChannelTypeAnthropic
	case ZTAPIProtocolGemini:
		return channelType == constant.ChannelTypeGemini
	default:
		return false
	}
}

func ztapiRouteMatchesEvidence(route ztapiRouteAuthority, config *ZTAPIModelConfig) bool {
	if route.Managed {
		if ztapiChannelTypeSupportsProtocol(route.ChannelType, config.Protocol) {
			return true
		}
		return route.ChannelType == constant.ChannelTypeGemini &&
			route.Family == ZTAPIModelFamilyGemini &&
			config.Protocol == ZTAPIProtocolOpenAICompatible &&
			config.ProviderFamily == ZTAPIProviderGoogle &&
			ZTAPIModelModality(config.SourceModel) == ZTAPIModalityImage
	}
	family := ztapiLegacyFamilyForProvider(config.ProviderFamily)
	if family == "" {
		return false
	}
	routeFamily, ok := ztapiFamilyForTrustedRoute(route.ChannelType, route.BaseURL, false, route.Family)
	return ok && routeFamily == family
}

// ztapiMappedUpstreamModelByChannelTx reports, per enabled channel, the model
// name that channel actually sends upstream for sourceModel.  Only channels
// that declare an explicit, non-empty model_mapping entry are returned; every
// other channel keeps using the catalog source model verbatim.
func ztapiMappedUpstreamModelByChannelTx(tx *gorm.DB, sourceModel string, resolveTerminal bool) (map[int]string, error) {
	sourceModel = strings.TrimSpace(sourceModel)
	if sourceModel == "" {
		return map[int]string{}, nil
	}
	type channelMappingRow struct {
		ChannelID    int    `gorm:"column:id"`
		ModelMapping string `gorm:"column:model_mapping"`
	}
	var rows []channelMappingRow
	if err := tx.Table("channels").
		Select("channels.id AS id, channels.model_mapping AS model_mapping").
		Where("channels.status = ?", common.ChannelStatusEnabled).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	mapped := make(map[int]string, len(rows))
	for _, row := range rows {
		raw := strings.TrimSpace(row.ModelMapping)
		if raw == "" || raw == "{}" {
			continue
		}
		decoded := map[string]string{}
		if err := common.Unmarshal([]byte(raw), &decoded); err != nil {
			// A malformed mapping must never widen the evidence set; fall back
			// to the catalog name for that channel.
			continue
		}
		target := decoded[sourceModel]
		if resolveTerminal {
			current := sourceModel
			visited := map[string]bool{current: true}
			for {
				next := decoded[current]
				if next == "" || next == current {
					target = current
					break
				}
				if visited[next] {
					target = ""
					break
				}
				visited[next], current = true, next
			}
		} else {
			target = strings.TrimSpace(target)
		}
		if target == "" || target == sourceModel {
			continue
		}
		mapped[row.ChannelID] = target
	}
	return mapped, nil
}

func ztapiPublicationRouteIDsByGroupTx(
	tx *gorm.DB,
	config *ZTAPIModelConfig,
	freshDiscoveryChannels map[int]struct{},
) (map[string][]int, error) {
	result := make(map[string][]int)
	for _, group := range config.Groups() {
		groupColumn := `abilities."group"`
		if common.UsingMySQL {
			groupColumn = "abilities.`group`"
		}
		var routes []ztapiRouteAuthority
		err := tx.Table("abilities").
			Select("DISTINCT channels.id AS channel_id, channels.type AS channel_type, channels.base_url AS base_url, channels.ztapi_managed AS ztapi_managed, channels.ztapi_family AS ztapi_family").
			Joins("JOIN channels ON channels.id = abilities.channel_id").
			Where("abilities.model = ? AND abilities.enabled = ? AND channels.status = ?", config.SourceModel, true, common.ChannelStatusEnabled).
			Where(groupColumn+" = ?", group).
			Scan(&routes).Error
		if err != nil {
			return nil, err
		}
		for _, route := range routes {
			if _, discovered := freshDiscoveryChannels[route.ChannelID]; !discovered {
				continue
			}
			if ztapiRouteMatchesEvidence(route, config) {
				result[group] = append(result[group], route.ChannelID)
			}
		}
		sort.Ints(result[group])
	}
	return result, nil
}

func ztapiPublicationBlockersTx(tx *gorm.DB, config *ZTAPIModelConfig) ([]string, ztapiPublicationEvidence, error) {
	if tx == nil || config == nil {
		return nil, ztapiPublicationEvidence{}, errors.New("publication gate is not initialized")
	}
	blockers := make([]string, 0)
	evidence := ztapiPublicationEvidence{}
	healthOpen, healthErr := ztapiHealthPublicationOpenTx(tx, config.ID)
	if healthErr != nil {
		return nil, evidence, healthErr
	}
	if healthOpen {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerHealthCircuitOpen)
	}
	groups := config.Groups()
	if err := validateZTAPIPublicationGroups(groups); err != nil {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerGroupsMissing)
	}

	var identity ZTAPIModelIdentity
	identityErr := tx.First(&identity, "model_config_id = ?", config.ID).Error
	if errors.Is(identityErr, gorm.ErrRecordNotFound) {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerIdentityMissing)
	} else if identityErr != nil {
		return nil, evidence, identityErr
	} else {
		evidence.IdentityUpdatedAt = identity.UpdatedAt
		if identity.PublicName != config.PublicNameValue() || identity.Protocol != config.Protocol ||
			identity.ProviderFamily != config.ProviderFamily || identity.SourceReference == "" ||
			!IsSupportedZTAPIProtocol(identity.Protocol) ||
			!IsSupportedZTAPIProviderFamily(identity.ProviderFamily) {
			blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerIdentityInvalid)
		}
	}

	if config.PublicNameValue() == "" {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerIdentityInvalid)
	} else {
		var aliasConflicts int64
		if err := tx.Model(&ZTAPIModelConfig{}).
			Where("id <> ? AND source_model = ?", config.ID, config.PublicNameValue()).
			Count(&aliasConflicts).Error; err != nil {
			return nil, evidence, err
		}
		if aliasConflicts > 0 {
			blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerAliasConflict)
		}
	}

	var previous ZTAPIModelPublicationSnapshot
	if config.PublicationSnapshotID > 0 {
		err := tx.First(&previous, config.PublicationSnapshotID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, evidence, err
		}
	}
	var priceSource ZTAPIModelPriceSource
	priceErr := ztapiStabilityRetailSourceQuery20261211(tx, config).First(&priceSource).Error
	var dualRoutes []int
	if priceErr == nil && previous.PriceSourceID == priceSource.ID && previous.XcloudCostSourceID > 0 &&
		previous.ModelConfigID == config.ID && previous.SourceModel == config.SourceModel && previous.PublicName == config.PublicNameValue() &&
		priceSource.PricePolicy == string(ZTAPIPricePolicyYunxinBTier20261210) {
		if err := validateZTAPIStabilityAlternatePrice20261211(tx, &previous); err != nil {
			return nil, evidence, err
		}
		dualRoutes = previous.ChannelIDs()
	}
	xcloud20261128 := priceErr == nil && IsZTAPIXcloud20261128Policy(priceSource.PricePolicy)
	yunxinBTier20261210 := priceErr == nil && priceSource.PricePolicy == string(ZTAPIPricePolicyYunxinBTier20261210)
	cutoff := time.Now().UTC().Add(-ztapiPublicationEvidenceMaxAge).Unix()
	// A channel may rename the catalog source model on its way upstream through
	// model_mapping (for example "claude-opus-5" -> "claude-opus-5-hc" once the
	// supplier renames a pool product).  Discovery evidence records whatever the
	// upstream actually advertises, so it has to be matched against the mapped
	// name for those channels; matching the catalog name alone makes a correctly
	// mapped channel look undiscovered and silently blocks publication.
	mappedByChannel, err := ztapiMappedUpstreamModelByChannelTx(tx, config.SourceModel,
		config.SourceModel == ZTAPIGLM53FlashSource || xcloud20261128 || yunxinBTier20261210 ||
			priceErr == nil && (priceSource.PricePolicy == string(ZTAPIPricePolicySupplierAdmission20261019) ||
				priceSource.PricePolicy == string(ZTAPIPricePolicyYunxinFullCostGuard20261210) ||
				priceSource.PricePolicy == string(ZTAPIPricePolicyXcloudGLM53) ||
				priceSource.PricePolicy == string(ZTAPIPricePolicyXcloud20261114)))
	if err != nil {
		return nil, evidence, err
	}
	discoveryNames := make([]string, 0, len(mappedByChannel)+1)
	discoveryNames = append(discoveryNames, config.SourceModel)
	seenName := map[string]struct{}{config.SourceModel: {}}
	for _, mapped := range mappedByChannel {
		if _, ok := seenName[mapped]; ok {
			continue
		}
		seenName[mapped] = struct{}{}
		discoveryNames = append(discoveryNames, mapped)
	}
	type discoveryRow struct {
		ChannelID   int    `gorm:"column:channel_id"`
		SourceModel string `gorm:"column:source_model"`
	}
	var discoveryRows []discoveryRow
	discoveryQuery := tx.Table("ztapi_discovered_models").
		Select("DISTINCT ztapi_discovered_models.channel_id AS channel_id, ztapi_discovered_models.source_model AS source_model").
		Joins("JOIN ztapi_discovery_snapshots ON ztapi_discovery_snapshots.id = ztapi_discovered_models.snapshot_id").
		Where("ztapi_discovered_models.source_model IN ? AND ztapi_discovery_snapshots.fetched_at >= ?", discoveryNames, cutoff)
	if xcloud20261128 {
		discoveryQuery = discoveryQuery.Where("ztapi_discovery_snapshots.channel_id = ztapi_discovered_models.channel_id AND ztapi_discovery_snapshots.fetched_at <= ?", common.GetTimestamp())
	}
	if err := discoveryQuery.Scan(&discoveryRows).Error; err != nil {
		return nil, evidence, err
	}
	freshDiscoveryChannels := make(map[int]struct{}, len(discoveryRows))
	for _, row := range discoveryRows {
		expected := config.SourceModel
		if mapped, ok := mappedByChannel[row.ChannelID]; ok {
			expected = mapped
		}
		if row.SourceModel != expected {
			continue
		}
		freshDiscoveryChannels[row.ChannelID] = struct{}{}
	}
	if config.SourceModel == ZTAPIGLM53FlashSource && !xcloud20261128 && !yunxinBTier20261210 {
		var enterprise Channel
		channelErr := tx.Select("id", "base_url", "type", "ztapi_managed").
			Where("id = ? AND status = ?", 1, common.ChannelStatusEnabled).Take(&enterprise).Error
		physical := config.SourceModel
		if mapped, ok := mappedByChannel[1]; ok {
			physical = mapped
		}
		for id := range freshDiscoveryChannels {
			if channelErr != nil || !enterprise.ZTAPIManaged ||
				ValidateZTAPIEnterpriseGLM53FlashRoute(id, enterprise.GetBaseURL(), physical) != nil {
				delete(freshDiscoveryChannels, id)
			}
		}
	}
	if priceErr == nil && priceSource.PricePolicy == string(ZTAPIPricePolicySupplierAdmission20261019) {
		// A pool quote is not authority to send to another resource, or to a
		// different physical SKU that happens to be present in the same list.
		name, _, found := ztapiSupplierAdmissionPriceForSource20261019(config.SourceModel)
		candidate, candidateErr := FindZTAPISupplierAdmissionModel20261019(name)
		for channelID := range freshDiscoveryChannels {
			if !found || candidateErr != nil || candidate.SourceModel != config.SourceModel ||
				candidate.RequiredChannelID != channelID || candidate.UpstreamModel == "" ||
				mappedByChannel[channelID] != candidate.UpstreamModel {
				delete(freshDiscoveryChannels, channelID)
			}
		}
	}
	if priceErr == nil && priceSource.PricePolicy == string(ZTAPIPricePolicyYunxinFullCostGuard20261210) {
		for id := range freshDiscoveryChannels {
			var channel Channel
			err := tx.Select("id", "base_url", "ztapi_managed", "status").Where("id = ? AND status = ?", id, common.ChannelStatusEnabled).Take(&channel).Error
			physical := config.SourceModel
			if mapped, ok := mappedByChannel[id]; ok {
				physical = mapped
			}
			if err != nil || !channel.ZTAPIManaged || ValidateZTAPIYunxinFullCostGuardRoute20261210(config.SourceModel, id, channel.GetBaseURL(), physical) != nil {
				delete(freshDiscoveryChannels, id)
			}
		}
	}
	if yunxinBTier20261210 {
		routes := dualRoutes
		if len(routes) == 0 {
			routes = []int{2}
		}
		for id := range freshDiscoveryChannels {
			var channel Channel
			err := tx.Select("id", "base_url", "ztapi_managed", "status").Where("id = ? AND status = ?", id, common.ChannelStatusEnabled).Take(&channel).Error
			physical := config.SourceModel
			if mapped, ok := mappedByChannel[id]; ok {
				physical = mapped
			}
			if err != nil || !channel.ZTAPIManaged || ValidateZTAPIYunxinBTierPublicationRoute20261211(config.SourceModel, routes, id, channel.GetBaseURL(), physical) != nil {
				delete(freshDiscoveryChannels, id)
			}
		}
	}
	if priceErr == nil && priceSource.PricePolicy == string(ZTAPIPricePolicyXcloudGLM53) {
		var channel struct {
			ID      int
			BaseURL string
		}
		channelErr := tx.Table("channels").Select("id, base_url").Where("id = ? AND status = ?", 8, common.ChannelStatusEnabled).Take(&channel).Error
		physical := config.SourceModel
		if mapped, ok := mappedByChannel[8]; ok {
			physical = mapped
		}
		for id := range freshDiscoveryChannels {
			if channelErr != nil || ValidateZTAPIXcloudGLM53Route(config.SourceModel, id, channel.BaseURL, physical) != nil {
				delete(freshDiscoveryChannels, id)
			}
		}
	}
	if priceErr == nil && priceSource.PricePolicy == string(ZTAPIPricePolicyXcloud20261114) {
		for id := range freshDiscoveryChannels {
			var channel Channel
			err := tx.Select("id", "base_url", "ztapi_managed", "status", "model_mapping").Where("id = ? AND status = ?", id, common.ChannelStatusEnabled).Take(&channel).Error
			if err != nil {
				delete(freshDiscoveryChannels, id)
				continue
			}
			if _, err := ztapiXcloudChannelPhysical20261114(&channel, config.SourceModel); err != nil {
				delete(freshDiscoveryChannels, id)
			}
		}
	}
	if priceErr == nil && isZTAPICashMarginPolicy20261030(priceSource.PricePolicy) {
		contract, contractErr := ztapiCashContractFor20261030(config.SourceModel)
		for id := range freshDiscoveryChannels {
			allowed := slices.Contains(contract.channelIDs(), id)
			if config.SourceModel == "gemini-3.1-pro-preview" {
				allowed = id == 1
			}
			if contractErr != nil || !allowed {
				delete(freshDiscoveryChannels, id)
			}
		}
	}
	if priceErr == nil && ztapiQuotationRouteRestrictionApplies20261030(&priceSource) {
		for id := range freshDiscoveryChannels {
			if !ztapiQuotationSourceChannelPermitted20261030(&priceSource, id) {
				delete(freshDiscoveryChannels, id)
			}
		}
	}
	if xcloud20261128 {
		_, sourceErr := ztapiXcloudRules20261128(&priceSource)
		for id := range freshDiscoveryChannels {
			quotedGroup, known := ZTAPIXcloudChannelGroup20261128(id)
			if sourceErr != nil || priceSource.SourceModel != config.SourceModel || !known || quotedGroup != priceSource.SpendTier {
				delete(freshDiscoveryChannels, id)
				continue
			}
			var channel Channel
			channelErr := tx.Select("id", "base_url", "type", "ztapi_managed", "status", "model_mapping", "models", "group").
				Where("id = ?", id).Take(&channel).Error
			if channelErr != nil {
				if !errors.Is(channelErr, gorm.ErrRecordNotFound) {
					return nil, evidence, channelErr
				}
				delete(freshDiscoveryChannels, id)
				continue
			}
			_, routeErr := ztapiXcloudChannelPhysical20261128(&channel, config.SourceModel, priceSource.SpendTier)
			groupsMatch := true
			for _, group := range groups {
				if !slices.Contains(channel.GetGroups(), group) {
					groupsMatch = false
					break
				}
			}
			// Stale abilities cannot preserve a removed model or customer group.
			if routeErr != nil || !ztapiChannelTypeSupportsProtocol(channel.Type, config.Protocol) ||
				!slices.Contains(channel.GetModels(), config.SourceModel) || !groupsMatch {
				delete(freshDiscoveryChannels, id)
			}
		}
	}
	if len(freshDiscoveryChannels) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerDiscoveryStale)
	}

	routesByGroup, err := ztapiPublicationRouteIDsByGroupTx(tx, config, freshDiscoveryChannels)
	if err != nil {
		return nil, evidence, err
	}
	routeSet := map[int]struct{}{}
	for _, group := range groups {
		if len(routesByGroup[group]) == 0 {
			blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerRouteUnavailable)
		}
		for _, channelID := range routesByGroup[group] {
			routeSet[channelID] = struct{}{}
		}
	}
	routeIDs := make([]int, 0, len(routeSet))
	for channelID := range routeSet {
		routeIDs = append(routeIDs, channelID)
	}
	sort.Ints(routeIDs)
	modality := ZTAPIModelModality(config.SourceModel)
	imageEvidenceRequired := modality == ZTAPIModalityImage
	videoEvidenceRequired := modality == ZTAPIModalityVideo
	mediaEvidenceRequired := imageEvidenceRequired || videoEvidenceRequired
	var mediaPriceContract ZTAPIMediaPriceContract
	mediaPriceContractValid := false
	if mediaEvidenceRequired && priceErr == nil {
		contract, contractErr := parseZTAPIMediaPriceContract(priceSource.MediaPriceContractJSON)
		canonical, canonicalErr := canonicalizeZTAPIMediaPriceContract(priceSource.MediaPriceContractJSON)
		if contractErr == nil && canonicalErr == nil && canonical == priceSource.MediaPriceContractJSON && contract.Modality == modality {
			mediaPriceContract = contract
			mediaPriceContractValid = true
		}
	}

	var verifications []ZTAPIModelVerification
	if len(routeIDs) > 0 {
		if err := tx.Where("model_config_id = ? AND channel_id IN ? AND verified_at >= ?", config.ID, routeIDs, cutoff).
			Order("verified_at DESC, id DESC").Find(&verifications).Error; err != nil {
			return nil, evidence, err
		}
	}
	latestByChannel := make(map[int]ZTAPIModelVerification)
	for _, verification := range verifications {
		if _, exists := latestByChannel[verification.ChannelID]; !exists {
			latestByChannel[verification.ChannelID] = verification
		}
	}
	nonStreaming := make(map[int]ZTAPIModelVerification)
	streaming := make(map[int]ZTAPIModelVerification)
	usage := make(map[int]ZTAPIModelVerification)
	complete := make(map[int]ZTAPIModelVerification)
	embedding := modality == ZTAPIModalityEmbedding
	imageContracts := make(map[int]string)
	videoContracts := make(map[int]string)
	mediaResults := make(map[int]ZTAPIModelVerification)
	videoCreates := make(map[int]ZTAPIModelVerification)
	videoFetches := make(map[int]ZTAPIModelVerification)
	videoTerminals := make(map[int]ZTAPIModelVerification)
	videoRestartRecoveries := make(map[int]ZTAPIModelVerification)
	videoSettlementIdempotences := make(map[int]ZTAPIModelVerification)
	for channelID, verification := range latestByChannel {
		if verification.Protocol != config.Protocol {
			continue
		}
		if imageEvidenceRequired {
			contract, canonical, contractErr := types.ParseZTAPIImageProtocolContract(verification.ImageProtocolContractJSON)
			if verification.Modality != ZTAPIModalityImage || contractErr != nil || canonical != verification.ImageProtocolContractJSON ||
				contract.ProviderModel != config.SourceModel || verification.StreamingRequired || verification.StreamingPassed ||
				!mediaPriceContractValid || types.ValidateZTAPIImagePriceProtocolCompatibilityForOperation(mediaPriceContract, contract, "generation") != nil ||
				(contract.Capabilities.SupportsEdits && types.ValidateZTAPIImagePriceProtocolCompatibilityForOperation(mediaPriceContract, contract, "edit") != nil) {
				continue
			}
			imageContracts[channelID] = canonical
		} else if videoEvidenceRequired {
			contract, canonical, contractErr := types.ParseZTAPIVideoProtocolContract(verification.VideoProtocolContractJSON)
			if verification.Modality != ZTAPIModalityVideo || contractErr != nil || canonical != verification.VideoProtocolContractJSON ||
				contract.ProviderModel != config.SourceModel || verification.StreamingRequired || verification.StreamingPassed ||
				!mediaPriceContractValid || types.ValidateZTAPIVideoPriceProtocolCompatibility(mediaPriceContract, contract) != nil {
				continue
			}
			videoContracts[channelID] = canonical
		} else if embedding {
			if verification.Modality != ZTAPIModalityEmbedding || verification.StreamingRequired || verification.StreamingPassed ||
				verification.PromptTokens <= 0 || verification.TotalTokens != verification.PromptTokens || verification.CompletionTokens != 0 {
				continue
			}
		} else if verification.Modality != "" && verification.Modality != ZTAPIModalityText {
			continue
		}
		if !verification.NonStreamingPassed {
			continue
		}
		nonStreaming[channelID] = verification
		if verification.StreamingRequired && !verification.StreamingPassed {
			continue
		}
		streaming[channelID] = verification
		if !verification.UsageReconciled {
			continue
		}
		usage[channelID] = verification
		if mediaEvidenceRequired {
			if !verification.MediaResultValid {
				continue
			}
			mediaResults[channelID] = verification
		}
		if videoEvidenceRequired {
			if !verification.VideoCreatePassed {
				continue
			}
			videoCreates[channelID] = verification
			if !verification.VideoFetchPassed {
				continue
			}
			videoFetches[channelID] = verification
			if !verification.VideoTerminalPassed {
				continue
			}
			videoTerminals[channelID] = verification
			if !verification.VideoRestartRecoveryPassed {
				continue
			}
			videoRestartRecoveries[channelID] = verification
			if !verification.VideoSettlementIdempotencePassed {
				continue
			}
			videoSettlementIdempotences[channelID] = verification
		}
		if !verification.InvalidKeyClassified || !verification.InsufficientBalanceClassified ||
			!verification.RateLimitClassified || !verification.TimeoutClassified {
			continue
		}
		complete[channelID] = verification
	}
	if imageEvidenceRequired && len(imageContracts) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerImageProtocol)
	}
	if videoEvidenceRequired && len(videoContracts) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerVideoProtocol)
	}
	if len(nonStreaming) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerNonStreaming)
	}
	if len(streaming) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerStreaming)
	}
	if len(usage) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerUsage)
	}
	if mediaEvidenceRequired && len(mediaResults) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerMediaResult)
	}
	if videoEvidenceRequired && len(videoCreates) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerVideoCreate)
	}
	if videoEvidenceRequired && len(videoFetches) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerVideoFetch)
	}
	if videoEvidenceRequired && len(videoTerminals) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerVideoTerminal)
	}
	if videoEvidenceRequired && len(videoRestartRecoveries) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerVideoRestartRecovery)
	}
	if videoEvidenceRequired && len(videoSettlementIdempotences) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerVideoSettlementIdempotence)
	}
	if len(complete) == 0 {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerErrorClassification)
	}
	for _, group := range groups {
		covered := false
		for _, channelID := range routesByGroup[group] {
			if verification, ok := complete[channelID]; ok {
				if imageEvidenceRequired && imageContracts[channelID] == "" {
					continue
				}
				if videoEvidenceRequired && videoContracts[channelID] == "" {
					continue
				}
				covered = true
				evidence.AllowedChannelIDs = append(evidence.AllowedChannelIDs, channelID)
				evidence.VerificationIDs = append(evidence.VerificationIDs, verification.ID)
			}
		}
		if !covered && len(routesByGroup[group]) > 0 && len(complete) > 0 {
			blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerErrorClassification)
		}
	}
	evidence.AllowedChannelIDs = uniqueSortedInts(evidence.AllowedChannelIDs)
	evidence.VerificationIDs = uniqueSortedInt64s(evidence.VerificationIDs)
	if len(dualRoutes) != 0 {
		if ztapiStabilityDualPair20261211(config.SourceModel, evidence.AllowedChannelIDs) {
			evidence.XcloudCostSourceID = previous.XcloudCostSourceID
			evidence.AllowedChannelIDs = []int{ZTAPIStabilityPrimary20261211(config.SourceModel), 2}
		} else {
			blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerErrorClassification)
		}
	}
	if imageEvidenceRequired && len(evidence.AllowedChannelIDs) > 0 {
		evidence.ImageProtocolContractJSON = imageContracts[evidence.AllowedChannelIDs[0]]
		for _, channelID := range evidence.AllowedChannelIDs[1:] {
			if imageContracts[channelID] != evidence.ImageProtocolContractJSON {
				blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerImageProtocol)
			}
		}
	}
	if videoEvidenceRequired && len(evidence.AllowedChannelIDs) > 0 {
		evidence.VideoProtocolContractJSON = videoContracts[evidence.AllowedChannelIDs[0]]
		for _, channelID := range evidence.AllowedChannelIDs[1:] {
			if videoContracts[channelID] != evidence.VideoProtocolContractJSON {
				blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerVideoProtocol)
			}
		}
	}

	if errors.Is(priceErr, gorm.ErrRecordNotFound) {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerPriceMissing)
	} else if priceErr != nil {
		return nil, evidence, priceErr
	} else if mediaEvidenceRequired && !mediaPriceContractValid {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerPriceIncomplete)
	} else if !ztapiPublicationPriceBasisPermittedTx(tx, &priceSource) {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerEnterprisePrice)
	} else if priceSource.SourceModel != config.SourceModel || ValidateZTAPIModelPriceSource(&priceSource) != nil {
		blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerPriceIncomplete)
	} else {
		preview, previewErr := BuildZTAPIModelPricePreview(&priceSource)
		if mediaEvidenceRequired {
			if previewErr != nil || len(preview.SaleUSD) == 0 {
				blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerPriceIncomplete)
			} else {
				evidence.PriceSourceID = priceSource.ID
			}
		} else if previewErr != nil || preview.InputCostUSDPerMillion == "" || preview.OutputCostUSDPerMillion == "" ||
			!config.HasCompletePricing() ||
			!ztapiStoredPriceMatchesPreview(config.InputCostPerMillion, preview.InputCostUSDPerMillion) ||
			!ztapiStoredPriceMatchesPreview(config.OutputCostPerMillion, preview.OutputCostUSDPerMillion) ||
			!ztapiStoredPriceMatchesPreview(config.InputPricePerMillion, preview.InputSaleUSDPerMillion) ||
			!ztapiStoredPriceMatchesPreview(config.OutputPricePerMillion, preview.OutputSaleUSDPerMillion) ||
			!ztapiCacheRatiosMatchPreview(config, preview) {
			blockers = appendZTAPIBlocker(blockers, ZTAPIPublicationBlockerPriceIncomplete)
		} else {
			evidence.PriceSourceID = priceSource.ID
		}
	}
	if err := ValidateZTAPIQuotationIdentity(config.SourceModel, config.PublicNameValue(),
		config.Protocol, config.ProviderFamily, priceSource.SourceDocumentChecksum); err != nil {
		blockers = appendZTAPIBlocker(blockers, err.Error())
	}
	sort.Strings(blockers)
	return blockers, evidence, nil
}

func ztapiPublicationPriceBasisPermitted(source *ZTAPIModelPriceSource) bool {
	return ztapiPublicationPriceBasisPermittedTx(DB, source)
}

func ztapiPublicationPriceBasisPermittedTx(tx *gorm.DB, source *ZTAPIModelPriceSource) bool {
	if source == nil {
		return false
	}
	if isZTAPIDatedRetailPolicy20261107(source.PricePolicy) {
		return ValidateZTAPIPriceReductionSource20261107(tx, source) == nil
	}
	if isZTAPICashMarginPolicy20261030(source.PricePolicy) {
		return ValidateZTAPICashMarginSource20261030(tx, source) == nil
	}
	if source.PricePolicy == string(ZTAPIPricePolicyXcloudGLM53) {
		return validateZTAPIXcloudGLM53Price(source) == nil
	}
	if source.PricePolicy == string(ZTAPIPricePolicyXcloud20261114) {
		_, err := ztapiXcloudRules20261114(source)
		return err == nil
	}
	if IsZTAPIXcloud20261128Policy(source.PricePolicy) {
		_, err := ztapiXcloudRules20261128(source)
		return err == nil
	}
	if source.PricePolicy == string(ZTAPIPricePolicyYunxinFullCostGuard20261210) {
		_, err := ztapiYunxinFullCostGuardRules20261210(source)
		return err == nil
	}
	if source.PricePolicy == string(ZTAPIPricePolicyYunxinBTier20261210) {
		_, _, err := ztapiYunxinBTierRules20261210(source)
		return err == nil
	}
	if source.PricePolicy == string(ZTAPIPricePolicyYunxinImage20261211) {
		return validateZTAPIYunxinImagePrice20261211(source) == nil
	}
	if source.PricePolicy == string(ZTAPIPricePolicySupplierAdmission20261019) {
		_, _, err := ztapiSupplierAdmissionFrozenRules20261019(source)
		return err == nil
	}
	if source.SourceDocumentChecksum == ZTAPISupplierWorkbook20261019SHA256 {
		return ValidateZTAPISupplierPriceSource20261019(tx, source) == nil
	}
	if source.SourceDocumentChecksum == ZTAPIQuotation929SHA256 {
		return validateZTAPI929PriceSource(source) == nil
	}
	if quote, err := ZTAPIQuotationABEntries(); err == nil && source.SourceDocumentChecksum == quote.WorkbookSHA256 {
		return validateZTAPIABPriceSource(source) == nil
	}
	return ztapiEnterprisePriceBasis(source.SourceModel, source.ResourceType)
}

func ztapiCacheRatiosMatchPreview(config *ZTAPIModelConfig, preview *ZTAPIModelPricePreview) bool {
	actual := map[string]float64{
		"cache_read_ratio":        config.CacheReadRatio,
		"cache_creation_ratio":    config.CacheCreationRatio,
		"cache_creation_5m_ratio": config.CacheCreation5mRatio,
		"cache_creation_1h_ratio": config.CacheCreation1hRatio,
	}
	for column, expected := range ztapiQuotedCacheRatios(preview) {
		if !ztapiStoredPriceMatchesPreview(actual[column], decimal.NewFromFloat(expected).String()) {
			return false
		}
	}
	return true
}

func uniqueSortedInts(values []int) []int {
	set := make(map[int]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	result := make([]int, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Ints(result)
	return result
}

func uniqueSortedInt64s(values []int64) []int64 {
	set := make(map[int64]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	result := make([]int64, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

func ZTAPIPublicationBlockers(configID int) ([]string, error) {
	if DB == nil {
		return nil, errors.New("ZTAPI database is not initialized")
	}
	var config ZTAPIModelConfig
	if err := DB.First(&config, configID).Error; err != nil {
		return nil, err
	}
	blockers, _, err := ztapiPublicationBlockersTx(DB, &config)
	return blockers, err
}

func createZTAPIModelPublicationSnapshotTx(
	tx *gorm.DB,
	config *ZTAPIModelConfig,
	nextVersion uint64,
	evidence ztapiPublicationEvidence,
) (*ZTAPIModelPublicationSnapshot, error) {
	imageSaleContract, err := inheritZTAPIImageSaleContractTx(tx, config, evidence.PreviousPublicationSnapshotID)
	if err != nil {
		return nil, err
	}
	if evidence.CacheWritePricingMode == "" {
		var boundSource ZTAPIModelPriceSource
		skipInherit := evidence.PriceSourceID > 0 &&
			tx.Select("price_policy").First(&boundSource, evidence.PriceSourceID).Error == nil &&
			boundSource.PricePolicy == string(ZTAPIPricePolicyYunxinBTier20261210)
		if !skipInherit {
			var previous ZTAPIModelPublicationSnapshot
			// Ordinary PUTs omit the pointer, and unpublishing clears it. Recover
			// the approved policy from immutable history for this exact identity.
			if err := tx.Where("model_config_id = ? AND source_model = ? AND public_name = ? AND protocol = ? AND provider_family = ? AND cache_write_pricing_mode <> ?",
				config.ID, config.SourceModel, config.PublicNameValue(), config.Protocol, config.ProviderFamily, "").
				Order("model_version DESC, id DESC").Limit(1).Find(&previous).Error; err != nil {
				return nil, err
			}
			evidence.CacheWritePricingMode = previous.CacheWritePricingMode
		}
	}
	channels, _ := json.Marshal(evidence.AllowedChannelIDs)
	verifications, _ := json.Marshal(evidence.VerificationIDs)
	snapshot := &ZTAPIModelPublicationSnapshot{
		ModelConfigID: config.ID, ModelVersion: nextVersion,
		SourceModel: config.SourceModel, PublicName: config.PublicNameValue(),
		Protocol: config.Protocol, ProviderFamily: config.ProviderFamily,
		EnabledGroups: config.EnabledGroups, AllowedChannelIDs: string(channels),
		PriceSourceID: evidence.PriceSourceID, VerificationIDs: string(verifications),
		XcloudCostSourceID:        evidence.XcloudCostSourceID,
		CacheWritePricingMode:     evidence.CacheWritePricingMode,
		ImageSaleContractJSON:     imageSaleContract,
		ImageProtocolContractJSON: evidence.ImageProtocolContractJSON,
		VideoProtocolContractJSON: evidence.VideoProtocolContractJSON,
		InputPricePerMillion:      config.InputPricePerMillion, OutputPricePerMillion: config.OutputPricePerMillion,
		CacheReadRatio: config.CacheReadRatio, CacheCreationRatio: config.CacheCreationRatio,
		CacheCreation5mRatio: config.CacheCreation5mRatio, CacheCreation1hRatio: config.CacheCreation1hRatio,
		ImageRatio: config.ImageRatio, AudioRatio: config.AudioRatio,
		AudioCompletionRatio: config.AudioCompletionRatio,
		IdentityUpdatedAt:    evidence.IdentityUpdatedAt, CreatedAt: common.GetTimestamp(),
	}
	if err := tx.Create(snapshot).Error; err != nil {
		return nil, err
	}
	return snapshot, nil
}
