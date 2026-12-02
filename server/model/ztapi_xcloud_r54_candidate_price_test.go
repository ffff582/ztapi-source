package model

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func r54Usage(p, c, cr, short, hour int64, gpt bool) map[string]int64 {
	w := ZTAPIBillingDimensionCacheWrite5m
	if gpt {
		w = ZTAPIBillingDimensionCacheWrite
	}
	return map[string]int64{"input_tokens": p, "output_tokens": c, "cache_read": cr, w: short, "cache_write_1h": hour}
}

func TestR54CandidateReceipts(t *testing.T) {
	// R54: disjoint supplier-billed units; repeats are separate stream/nonstream bills.
	type row struct {
		model                             string
		p, c, cr, w, h, actual, old, want int64
		repeats                           int
	}
	rows := []row{
		{"claude-haiku-5-5", 16, 4, 0, 0, 0, 2, 1, 2, 2},
		{"claude-sonnet-5-5", 16, 4, 0, 0, 0, 20, 13, 13, 2},
		{"claude-fable-5-2", 16, 26, 0, 0, 0, 584, 372, 372, 1},
		{"claude-fable-5-2", 16, 46, 0, 0, 0, 984, 626, 627, 1},
		{"claude-haiku-5-5", 6324, 4, 0, 0, 0, 317, 202, 202, 1},
		{"claude-sonnet-5-5", 6399, 4, 0, 0, 0, 6403, 4075, 4075, 1},
		{"claude-fable-5-2", 6397, 21, 0, 0, 0, 26008, 16551, 16551, 1},
		{"claude-haiku-5-5", 13, 4, 0, 32, 6279, 632, 402, 403, 1},
		{"claude-sonnet-5-5", 13, 4, 0, 72, 6314, 12735, 8104, 8105, 1},
		{"claude-sonnet-5-5", 17, 4, 0, 72, 6314, 12739, 8107, 8107, 1},
		{"claude-fable-5-2", 13, 13, 0, 291, 6093, 50511, 32144, 32144, 1},
		{"claude-fable-5-2", 17, 18, 0, 291, 6093, 50627, 32217, 32218, 1},
		{"gpt-6.1-terra", 167, 5, 4224, 0, 0, 202, 128, 129, 2},
		{"gpt-6.2-astra", 5425, 5, 0, 0, 0, 21800, 13873, 13873, 1},
		{"gpt-6.2-astra", 177, 5, 5248, 0, 0, 1858, 1182, 1183, 1},
		{"gpt-6.2-sol", 935, 5, 3456, 0, 0, 1133, 721, 721, 2},
		{"gpt-6.1-terra", 2155, 5, 4224, 0, 0, 1196, 761, 762, 1},
		{"gpt-6.2-astra", 7371, 5, 0, 0, 0, 29584, 18827, 18827, 1},
		{"gpt-6.2-sol", 2128, 5, 4224, 0, 0, 2364, 1505, 1505, 1},
	}
	var totalCash, totalOld, totalNew int64
	n := 0
	for _, r := range rows {
		gpt := r.model[0] == 'g'
		channel, group := 4, "claude-max"
		if gpt {
			channel, group = 7, "gpt-plus"
		}
		rule, err := BuildZTAPIXcloudR54CandidatePrice(r.model, channel, group, nil)
		require.NoError(t, err)
		usage := r54Usage(r.p, r.c, r.cr, r.w, r.h, gpt)
		q, err := rule.Quote(usage)
		require.NoError(t, err)
		require.Equal(t, r.old, q.BaseQuota)
		require.Equal(t, r.want, q.CandidateQuota)
		require.Equal(t, r.actual, q.ModeledCashMicros)
		require.NoError(t, rule.CheckReceipt(usage, r.want, r.actual))
		n += r.repeats
		totalCash += int64(r.repeats) * r.actual
		totalOld += int64(r.repeats) * q.BaseQuota
		totalNew += int64(r.repeats) * q.CandidateQuota
	}
	require.Equal(t, 23, n)
	require.EqualValues(t, 221056, totalCash)
	require.EqualValues(t, 140674, totalOld)
	require.EqualValues(t, 140684, totalNew)
}

func TestR54CandidateBoundaries(t *testing.T) {
	r, err := BuildZTAPIXcloudR54CandidatePrice("claude-haiku-5-5", 4, "claude-max", nil)
	require.NoError(t, err)
	for _, v := range [][4]int64{{0, 0, 0, 0}, {1, 1, 0, 1}, {5, 5, 2, 2}, {16, 11, 4, 3}, {21, 24, 7, 5}, {16000, 4000, 1800, 1146}} {
		usage := r54Usage(v[0], v[1], 0, 0, 0, false)
		q, e := r.Quote(usage)
		require.NoError(t, e)
		require.Equal(t, v[2], q.ModeledCashMicros)
		require.Equal(t, v[3], q.CandidateQuota)
	}
	u := r54Usage(21, 24, 0, 0, 0, false)
	require.Error(t, r.CheckReceipt(u, 5, 8))                               // supplier ceiling, not total half-up
	require.Error(t, r.CheckReceipt(r54Usage(10, 2, 0, 0, 0, false), 1, 2)) // two individually rounded half-micro items
	require.Error(t, r.CheckReceipt(u, 6, 7))                               // even an overcharge is not the candidate contract
	require.Error(t, r.CheckReceipt(u, 4, 7))
	require.Error(t, r.CheckReceipt(u, 5, -1))
	require.Error(t, r.CheckReceipt(u, 5, math.MaxInt64))
	delete(u, "cache_write_1h")
	_, err = r.Quote(u)
	require.Error(t, err)
	u["unknown"] = 0
	_, err = r.Quote(u)
	require.Error(t, err)
	u = r54Usage(-1, 0, 0, 0, 0, false)
	_, err = r.Quote(u)
	require.Error(t, err)
	u = r54Usage(math.MaxInt64, math.MaxInt64, 0, 0, 0, false)
	_, err = r.Quote(u)
	require.Error(t, err)
	for _, x := range []struct {
		m string
		c int
		g string
	}{{"glm-5.2", 8, "国产"}, {"claude-haiku-5-5", 5, "claude-kiro"}, {"claude-fable-5-2", 4, "svip"}, {"gpt-6.2-sol", 4, "claude-max"}} {
		_, err := BuildZTAPIXcloudR54CandidatePrice(x.m, x.c, x.g, nil)
		require.Error(t, err)
	}
}

func TestR54CandidatePreservesBoundParentWithoutMutation(t *testing.T) {
	name := "gpt-6.2-sol"
	cfg := xcloudConfig20261128(name, "zt-gpt-6.2-sol", ZTAPIProviderOpenAI)
	cfg.ID = 160
	parent, err := BuildZTAPIXcloudPriceSource20261128(cfg, "gpt-plus", 1, `[{"conditions":[],"sale":{"input_tokens":"8"}}]`)
	require.NoError(t, err)
	parent.ID = 1900
	before := parent
	r, err := BuildZTAPIXcloudR54CandidatePrice(name, 7, "gpt-plus", &parent)
	require.NoError(t, err)
	u := r54Usage(100, 0, 0, 0, 0, true)
	q, err := r.Quote(u)
	require.NoError(t, err)
	require.EqualValues(t, 400, q.BaseQuota)
	require.Equal(t, q.BaseQuota, q.CandidateQuota)
	require.Equal(t, "validated_parent_retail", q.RetailBasis)
	require.Equal(t, "blocked_preview_only", q.PublicationStatus)
	require.Equal(t, before, parent)
	for _, change := range []func(*ZTAPIModelPriceSource){
		func(s *ZTAPIModelPriceSource) { s.ID++ }, func(s *ZTAPIModelPriceSource) { s.ModelConfigID++ },
		func(s *ZTAPIModelPriceSource) { s.SourceDocumentChecksum = "" }, func(s *ZTAPIModelPriceSource) { s.TokenPriceRulesJSON = "[]" },
	} {
		changed := parent
		change(&changed)
		_, err := BuildZTAPIXcloudR54CandidatePrice(name, 7, "gpt-plus", &changed)
		require.Error(t, err)
	}
}

func TestR54CandidateMixedDimensions(t *testing.T) {
	// Independent fixed-point Haiku oracle (per-million rates * tokens = micro-U).
	r, err := BuildZTAPIXcloudR54CandidatePrice("claude-haiku-5-5", 4, "claude-max", nil)
	require.NoError(t, err)
	for i := int64(0); i < 1024; i++ {
		p, c, cr, w, h := i%45, i%31, (i*11)%63, (i*19)%27, i%113
		cost := (p*500 + c*2500 + cr*50 + w*625 + h*1000 + 5000) / 10000
		base := (p*637 + c*3182 + cr*64 + w*796 + h*1273 + 10000) / 20000
		if base == 0 && p+c+cr+w+h > 0 {
			base = 1
		}
		q, err := r.Quote(r54Usage(p, c, cr, w, h, false))
		require.NoError(t, err)
		require.Equal(t, cost, q.ModeledCashMicros)
		require.Equal(t, base, q.BaseQuota)
		require.GreaterOrEqual(t, q.CandidateQuota, base)
		require.GreaterOrEqual(t, 11*q.FaceMicros, 14*cost)
		if q.CandidateQuota > base {
			require.Less(t, 22*(q.CandidateQuota-1), 14*cost)
		}
	}
}

func TestR54CandidateIntegerDomain(t *testing.T) {
	// D=11*k+r: the exact integer minimum repeats modulo 11 with offset 7*k.
	limit := int64(math.MaxInt32) * 11 / 7
	for _, k := range []int64{0, 1, 1729, limit/11 - 1, limit / 11} {
		for rem := int64(0); rem < 11; rem++ {
			d := 11*k + rem
			q, e := r54StressMinimum(d)
			if d > limit {
				require.Error(t, e)
				continue
			}
			require.NoError(t, e)
			require.GreaterOrEqual(t, 22*q, 14*d)
			if q > 0 {
				require.Less(t, 22*(q-1), 14*d)
			}
		}
	}
	for _, d := range []int64{-1, limit + 1, math.MaxInt64} {
		_, e := r54StressMinimum(d)
		require.Error(t, e)
	}
}
