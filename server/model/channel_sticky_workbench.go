package model

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math/bits"
	"sort"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func workbenchHRWScore(affinityKey string, channelID int, weight int) (hi uint64, lo uint64) {
	w := uint64(max(weight, 1))
	sum := sha256.Sum256([]byte(affinityKey + ":" + strconv.Itoa(channelID)))
	hashVal := binary.BigEndian.Uint64(sum[:8])
	if hashVal == 0 {
		hashVal = 1
	}
	// Deterministic 128-bit product (hashVal * effectiveWeight) gives stable
	// proportional preference without floating-point platform drift.
	return bits.Mul64(hashVal, w)
}

func pickStickyChannelFromSlice(candidates []*Channel, weights map[int]int, affinityKey string) *Channel {
	if len(candidates) == 0 {
		return nil
	}
	if len(candidates) == 1 {
		return candidates[0]
	}
	sorted := append([]*Channel(nil), candidates...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Id < sorted[j].Id })

	var best *Channel
	var bestHi, bestLo uint64
	for _, ch := range sorted {
		w := ch.GetWeight() + 10
		if custom, ok := weights[ch.Id]; ok {
			w = custom + 10
		}
		hi, lo := workbenchHRWScore(affinityKey, ch.Id, w)
		if best == nil || hi > bestHi || (hi == bestHi && (lo > bestLo || (lo == bestLo && ch.Id < best.Id))) {
			best, bestHi, bestLo = ch, hi, lo
		}
	}
	return best
}

// GetStickySatisfiedChannelWithAllowedIDs selects deterministically ONLY within
// the publication-authorized AllowedChannelIDs (minus attempted/disabled/open-circuit
// channels). It never expands beyond AllowedChannelIDs.
func GetStickySatisfiedChannelWithAllowedIDs(group, modelName string, retry int, allowed, attempted []int, affinityKey string) (*Channel, error) {
	if len(allowed) == 0 || affinityKey == "" {
		if len(attempted) > 0 {
			return GetUntriedSatisfiedChannel(group, modelName, allowed, attempted)
		}
		return GetRandomSatisfiedChannelWithAllowedIDs(group, modelName, retry, allowed)
	}
	tried := make(map[int]bool, len(attempted))
	for _, id := range attempted {
		tried[id] = true
	}
	remaining := make([]int, 0, len(allowed))
	for _, id := range allowed {
		if id > 0 && !tried[id] {
			remaining = append(remaining, id)
		}
	}
	if len(remaining) == 0 {
		return nil, nil
	}

	if !common.MemoryCacheEnabled {
		return getStickyChannelFromDB(group, modelName, retry, remaining, affinityKey)
	}

	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	channels := group2model2channels[group][modelName]
	if len(channels) == 0 {
		normalized := ratio_setting.FormatMatchingModelName(modelName)
		channels = group2model2channels[group][normalized]
	}
	if len(channels) == 0 {
		return nil, nil
	}
	allowSet := make(map[int]struct{}, len(remaining))
	for _, id := range remaining {
		allowSet[id] = struct{}{}
	}
	filtered := make([]*Channel, 0, len(remaining))
	uniquePriorities := make(map[int]bool)
	for _, id := range channels {
		if _, ok := allowSet[id]; !ok {
			continue
		}
		ch, ok := channelsIDM[id]
		if !ok {
			return nil, fmt.Errorf("数据库一致性错误，渠道# %d 不存在，请联系管理员修复", id)
		}
		if ch.Status != common.ChannelStatusEnabled {
			continue
		}
		filtered = append(filtered, ch)
		uniquePriorities[int(ch.GetPriority())] = true
	}
	if len(filtered) == 0 {
		return nil, nil
	}
	if len(filtered) == 1 {
		return filtered[0], nil
	}
	priorities := make([]int, 0, len(uniquePriorities))
	for p := range uniquePriorities {
		priorities = append(priorities, p)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(priorities)))
	if retry >= len(priorities) {
		retry = len(priorities) - 1
	}
	targetPriority := int64(priorities[retry])
	tier := make([]*Channel, 0, len(filtered))
	for _, ch := range filtered {
		if ch.GetPriority() == targetPriority {
			tier = append(tier, ch)
		}
	}
	return pickStickyChannelFromSlice(tier, nil, affinityKey), nil
}

func getStickyChannelFromDB(group, modelName string, retry int, allowedChannelIDs []int, affinityKey string) (*Channel, error) {
	var enabledIDs []int
	if err := DB.Model(&Channel{}).Where("id IN ? AND status = ?", allowedChannelIDs, common.ChannelStatusEnabled).Pluck("id", &enabledIDs).Error; err != nil {
		return nil, err
	}
	if len(enabledIDs) == 0 {
		return nil, nil
	}
	baseQuery := func() ([]int64, string, error) {
		for _, candidateModel := range []string{modelName, ratio_setting.FormatMatchingModelName(modelName)} {
			var priorities []int64
			err := DB.Model(&Ability{}).
				Where(commonGroupCol+" = ? AND model = ? AND enabled = ? AND channel_id IN ?", group, candidateModel, true, enabledIDs).
				Distinct("priority").Order("priority DESC").Pluck("priority", &priorities).Error
			if err != nil {
				return nil, "", err
			}
			if len(priorities) > 0 {
				return priorities, candidateModel, nil
			}
		}
		return nil, "", nil
	}
	priorities, matchedModel, err := baseQuery()
	if err != nil || len(priorities) == 0 {
		return nil, err
	}
	if retry >= len(priorities) {
		retry = len(priorities) - 1
	}
	var abilities []Ability
	if err := DB.Model(&Ability{}).
		Where(commonGroupCol+" = ? AND model = ? AND enabled = ? AND channel_id IN ? AND priority = ?",
			group, matchedModel, true, enabledIDs, priorities[retry]).
		Order("channel_id ASC").Find(&abilities).Error; err != nil {
		return nil, err
	}
	if len(abilities) == 0 {
		return nil, nil
	}
	ids := make([]int, 0, len(abilities))
	weights := make(map[int]int, len(abilities))
	for _, ab := range abilities {
		ids = append(ids, ab.ChannelId)
		weights[ab.ChannelId] = int(ab.Weight)
	}
	var channels []Channel
	if err := DB.Where("id IN ? AND status = ?", ids, common.ChannelStatusEnabled).Find(&channels).Error; err != nil {
		return nil, err
	}
	ptrs := make([]*Channel, 0, len(channels))
	for i := range channels {
		ptrs = append(ptrs, &channels[i])
	}
	return pickStickyChannelFromSlice(ptrs, weights, affinityKey), nil
}
