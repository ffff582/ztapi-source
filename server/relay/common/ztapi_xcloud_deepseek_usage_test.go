package common

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func xcloudDeepSeekV41UsageInfo(withWritePrice bool) *RelayInfo {
	info := quotedUsageInfo()
	info.RelayFormat = types.RelayFormatOpenAIResponses
	info.ChannelMeta = &ChannelMeta{
		ChannelId: 8, ChannelBaseUrl: "https://www.xcloudtoken.com", UpstreamModelName: "deepseek-v4.1-flash",
	}
	s := info.ZTAPIPublicationSnapshot
	s.SourceModel, s.PublicName, s.Modality = "deepseek-v4.1-flash", "zt-deepseek-v4.1-flash", "text"
	s.AllowedChannelIDs = []int{8}
	s.BillingDimensions = []string{"input_tokens", "output_tokens", "cache_read"}
	s.SaleUSD = map[string]string{"input_tokens": "0.06552", "output_tokens": "0.234", "cache_read": "0.00234"}
	if withWritePrice {
		s.BillingDimensions = append(s.BillingDimensions, "cache_write")
		s.SaleUSD["cache_write"] = "0.09"
	}
	return info
}

func deepSeekV41Usage(cacheFields, others string) []byte {
	return []byte(fmt.Sprintf(`{"usage":{"input_tokens":429,"output_tokens":2,"total_tokens":431,"input_tokens_details":{"cached_tokens":256,%s}%s}}`, cacheFields, others))
}

func TestXcloudDeepSeekV41CacheCreationSettlesOnlyWithFrozenPrice(t *testing.T) {
	for _, tc := range []struct {
		name  string
		write int
		price bool
	}{
		{"known zero", 0, false}, {"positive unpriced", 23, false}, {"positive quoted", 23, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := xcloudDeepSeekV41UsageInfo(tc.price)
			raw := deepSeekV41Usage(fmt.Sprintf(`"cache_creation_tokens":%d`, tc.write),
				`,"server_tool_use":{"tool_fetch":0,"tool_search":0}`)
			u := ObserveZTAPIOpenAIUsage(nil, info, raw)
			require.NotNil(t, u)
			v := ValidateZTAPIUsageDimensions(nil, info, u)
			require.Equal(t, int64(173-tc.write), usageDimension(t, v, "input_tokens").Quantity)
			require.Equal(t, int64(256), usageDimension(t, v, "cache_read").Quantity)
			require.Equal(t, int64(2), usageDimension(t, v, "output_tokens").Quantity)
			if tc.write > 0 {
				require.Equal(t, int64(tc.write), usageDimension(t, v, "cache_write").Quantity)
			}
			require.Equal(t, tc.write > 0 && !tc.price, v.Pending)
			if tc.price {
				require.Equal(t, "0.00000009", usageDimension(t, v, "cache_write").UnitPriceUSD)
			}
		})
	}
}

func TestXcloudDeepSeekV41UsageRejectsUnverifiedCharges(t *testing.T) {
	for _, tc := range []struct{ name, cache, tools, reason string }{
		{"tool search", `"cache_creation_tokens":0`, `,"server_tool_use":{"tool_fetch":0,"tool_search":1}`, "usage_unsupported_server_tool_charge"},
		{"tool fetch", `"cache_creation_tokens":0`, `,"server_tool_use":{"tool_fetch":9,"tool_search":0}`, "usage_unsupported_server_tool_charge"},
		{"unknown tool", `"cache_creation_tokens":0`, `,"server_tool_use":{"tool_image":0,"tool_search":0}`, "usage_unsupported_server_tool_charge"},
		{"incomplete tools", `"cache_creation_tokens":0`, `,"server_tool_use":{"tool_search":0}`, "usage_invalid_type"},
		{"tool string", `"cache_creation_tokens":0`, `,"server_tool_use":{"tool_fetch":"0","tool_search":0}`, "usage_invalid_quantity"},
		{"cache string", `"cache_creation_tokens":"0"`, "", "usage_invalid_type"},
		{"negative cache", `"cache_creation_tokens":-1`, "", "usage_invalid_quantity"},
		{"duplicate", `"cache_creation_tokens":0,"cache_creation_tokens":1`, "", "usage_invalid_json"},
		{"mismatched aliases", `"cache_creation_tokens":0,"cache_write_tokens":21`, "", "usage_alias_conflict"},
		{"case variant", `"Cache_creation_tokens":0`, "", "usage_alias_conflict"},
		{"cache exceeds total", `"cache_creation_tokens":174`, "", "usage_invalid_quantity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := xcloudDeepSeekV41UsageInfo(true)
			u := ObserveZTAPIOpenAIUsage(nil, info, deepSeekV41Usage(tc.cache, tc.tools))
			require.Nil(t, u)
			require.Contains(t, info.ZTAPIMetering.UsageIntegrityReasons, tc.reason)
			require.True(t, ValidateZTAPIUsageDimensions(nil, info, u).Pending)
		})
	}
}

func TestXcloudDeepSeekV41UsageRequiresExactRoute(t *testing.T) {
	for _, alter := range []func(*RelayInfo){
		func(i *RelayInfo) { i.ChannelId = 2 },
		func(i *RelayInfo) { i.ChannelBaseUrl = "https://ai.yunxinapi.com/hub" },
		func(i *RelayInfo) { i.UpstreamModelName = "deepseek-v4-flash" },
		func(i *RelayInfo) { i.ZTAPIPublicationSnapshot.AllowedChannelIDs = []int{4} },
		func(i *RelayInfo) { i.ZTAPIPublicationSnapshot.SourceModel = "glm-5.3" },
	} {
		i := xcloudDeepSeekV41UsageInfo(false)
		alter(i)
		u := ObserveZTAPIOpenAIUsage(nil, i, deepSeekV41Usage(`"cache_creation_tokens":0`, ""))
		require.Nil(t, u)
		require.Contains(t, i.ZTAPIMetering.UsageIntegrityReasons, "usage_unsupported_cache_field")
	}
}

func TestXcloudDeepSeekV41ChargeUsesAllReportedTokens(t *testing.T) {
	i := xcloudDeepSeekV41UsageInfo(false)
	const raw = `{"usage":{"input_tokens":505,"total_tokens":10145,"output_tokens":9640,"input_tokens_details":{"cached_tokens":256,"cache_creation_tokens":0},"server_tool_use":{"tool_fetch":0,"tool_search":0}}}`
	u := ObserveZTAPIOpenAIUsage(nil, i, []byte(raw))
	require.NotNil(t, u)
	v := ValidateZTAPIUsageDimensions(nil, i, u)
	require.False(t, v.Pending)
	require.Equal(t, int64(249), usageDimension(t, v, "input_tokens").Quantity)
	require.Equal(t, int64(256), usageDimension(t, v, "cache_read").Quantity)
	require.Equal(t, int64(9640), usageDimension(t, v, "output_tokens").Quantity)
}
