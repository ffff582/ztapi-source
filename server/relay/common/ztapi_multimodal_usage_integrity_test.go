package common

import (
	"testing"

	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func multimodalReceiptInfo(channel int, host, source, upstream string, format types.RelayFormat) *RelayInfo {
	info := quotedUsageInfo()
	info.RelayFormat = format
	info.ChannelMeta = &ChannelMeta{ChannelId: channel, ChannelBaseUrl: host, UpstreamModelName: upstream}
	snapshot := info.ZTAPIPublicationSnapshot
	snapshot.SourceModel = source
	snapshot.PublicName = "zt-" + source
	snapshot.AllowedChannelIDs = []int{channel}
	snapshot.VisionInlineInputChannelIDs = []int{channel}
	snapshot.BillingDimensions = append(snapshot.BillingDimensions, "cache_read", "cache_write")
	snapshot.SaleUSD["cache_read"] = "0.1"
	snapshot.SaleUSD["cache_write"] = "1.5"
	return info
}

func TestTrustedOpenAIMultimodalReceiptPartition(t *testing.T) {
	const yunxin = "https://ai.yunxinapi.com/hub"
	const xcloud = "https://www.xcloudtoken.com"
	const source = "gpt-6.2-sol"
	const counts = `"input_tokens":100,"output_tokens":3,"total_tokens":103,`
	const details = `"input_tokens_details":{"cached_tokens":20,"cache_write_tokens":5,"image_tokens":45,"text_tokens":30}`
	for _, tc := range []struct {
		name, host, model, fields, imageQuote string
		wantInput                             int64
	}{
		{"yunxin flat", yunxin, source + "-hc", counts + details, "", 75},
		{"xcloud flat", xcloud, source, counts + details, "", 75},
		{"separate positive quote", yunxin, source + "-hc", counts + details, "9", 30},
		{"zero image quote", yunxin, source + "-hc", counts + details, "0", 0},
		{"invalid image quote", yunxin, source + "-hc", counts + details, "invalid", 0},
		{"foreign host", "https://other.example/hub", source + "-hc", counts + details, "", 0},
		{"wrong upstream", yunxin, "gpt-6.1-sol-hc", counts + details, "", 0},
		{"text exceeds remainder", yunxin, source + "-hc", counts + `"input_tokens_details":{"cached_tokens":20,"cache_write_tokens":5,"image_tokens":45,"text_tokens":31}`, "", 0},
		{"image exceeds remainder", yunxin, source + "-hc", counts + `"input_tokens_details":{"cached_tokens":20,"cache_write_tokens":5,"image_tokens":76}`, "", 0},
		{"bad total", yunxin, source + "-hc", `"input_tokens":100,"output_tokens":3,"total_tokens":102,` + details, "", 0},
		{"missing total", yunxin, source + "-hc", `"input_tokens":100,"output_tokens":3,` + details, "", 0},
		{"explicit zero conflict", yunxin, source + "-hc", counts + details + `,"prompt_tokens_details":{"image_tokens":0}`, "", 0},
		{"matching aliases", yunxin, source + "-hc", counts + details + `,"prompt_tokens_details":{"image_tokens":45,"text_tokens":30,"cached_tokens":20}`, "", 75},
		{"split aliases", yunxin, source + "-hc", counts + `"input_tokens_details":{"cached_tokens":20,"cache_write_tokens":5,"image_tokens":45},"prompt_tokens_details":{"text_tokens":30}`, "", 75},
		{"text-only details", yunxin, source + "-hc", counts + `"input_tokens_details":{"cached_tokens":20,"cache_write_tokens":5,"image_tokens":0,"text_tokens":75}`, "", 75},
		{"image-only alias", yunxin, source + "-hc", counts + `"input_tokens_details":{"cached_tokens":20,"cache_write_tokens":5,"image_tokens":75}`, "", 75},
		{"misplaced image quantity", yunxin, source + "-hc", counts + details + `,"image_tokens":45`, "", 0},
		{"case-folded shadow", yunxin, source + "-hc", counts + `"input_tokens_details":{"image_tokens":45,"Image_Tokens":0,"text_tokens":30}`, "", 0},
		{"uncorroborated embedded billing", yunxin, source + "-hc", counts + details + `,"billing_usage":{"semantic":"anthropic"}`, "", 0},
		{"negative image", yunxin, source + "-hc", counts + `"input_tokens_details":{"image_tokens":-1,"text_tokens":100}`, "", 0},
		{"fractional text", yunxin, source + "-hc", counts + `"input_tokens_details":{"image_tokens":45,"text_tokens":1.5}`, "", 0},
		{"multimodal output not authorized", yunxin, source + "-hc", counts + details + `,"output_tokens_details":{"image_tokens":3}`, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := 2
			if tc.host == xcloud {
				channel = 7
			}
			info := multimodalReceiptInfo(channel, tc.host, source, tc.model, types.RelayFormatOpenAIResponses)
			if tc.imageQuote != "" {
				info.ZTAPIPublicationSnapshot.VisionInlineInputChannelIDs = nil
				info.ZTAPIPublicationSnapshot.BillingDimensions = append(info.ZTAPIPublicationSnapshot.BillingDimensions, "image_input_tokens")
				info.ZTAPIPublicationSnapshot.SaleUSD["image_input_tokens"] = tc.imageQuote
			}
			usage := ObserveZTAPIOpenAIUsage(nil, info, []byte(`{"usage":{`+tc.fields+`}}`))
			result := ValidateZTAPIUsageDimensions(nil, info, usage)
			require.Equal(t, tc.wantInput == 0, result.Pending, "%+v", result)
			if tc.wantInput > 0 {
				require.Equal(t, tc.wantInput, usageDimension(t, result, "input_tokens").Quantity)
				require.EqualValues(t, 20, usageDimension(t, result, "cache_read").Quantity)
				require.EqualValues(t, 5, usageDimension(t, result, "cache_write").Quantity)
				if tc.imageQuote != "" {
					require.EqualValues(t, 45, usageDimension(t, result, "image_input_tokens").Quantity)
				} else {
					require.Len(t, result.Dimensions, 4)
				}
			}
		})
	}
}

func TestMultimodalFlatInputRequiresTrustedRouteAndPositiveInputQuote(t *testing.T) {
	const source = "gpt-6.2-sol"
	const receipt = `{"usage":{"input_tokens":10,"output_tokens":3,"total_tokens":13,"prompt_tokens_details":{"image_tokens":9,"text_tokens":1}}}`
	for _, tc := range []struct {
		name   string
		mutate func(*RelayInfo)
	}{
		{"foreign channel", func(info *RelayInfo) {
			info.ChannelId = 4
			info.ZTAPIPublicationSnapshot.AllowedChannelIDs = []int{4}
			info.ZTAPIPublicationSnapshot.VisionInlineInputChannelIDs = []int{4}
		}},
		{"not authorized in snapshot", func(info *RelayInfo) { info.ZTAPIPublicationSnapshot.AllowedChannelIDs = []int{8} }},
		{"no inline tariff proof", func(info *RelayInfo) { info.ZTAPIPublicationSnapshot.VisionInlineInputChannelIDs = nil }},
		{"proof belongs to another channel", func(info *RelayInfo) { info.ZTAPIPublicationSnapshot.VisionInlineInputChannelIDs = []int{8} }},
		{"free standard input", func(info *RelayInfo) { info.ZTAPIPublicationSnapshot.SaleUSD["input_tokens"] = "0" }},
		{"non-text publication", func(info *RelayInfo) { info.ZTAPIPublicationSnapshot.Modality = "image" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := multimodalReceiptInfo(7, "https://www.xcloudtoken.com", source, source, types.RelayFormatOpenAIResponses)
			tc.mutate(info)
			usage := ObserveZTAPIOpenAIUsage(nil, info, []byte(receipt))
			result := ValidateZTAPIUsageDimensions(nil, info, usage)
			require.True(t, result.Pending)
			if info.ZTAPIPublicationSnapshot.Modality == "text" {
				require.Contains(t, result.MissingDimensions, "image_input_tokens")
				require.EqualValues(t, 9, usageDimension(t, result, "image_input_tokens").Quantity)
			} else {
				require.Nil(t, usage, "text receipt must not authorize native image billing")
			}
		})
	}
}

func TestGPTChatMultimodalReceiptRequiresExactTariffProof(t *testing.T) {
	const source = "gpt-6.1-terra"
	const receipt = `{"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13,"prompt_tokens_details":{"image_tokens":9,"text_tokens":1}}}`
	const responsesOnlyTTL = `{"usage":{"input_tokens":10,"output_tokens":3,"total_tokens":13,"input_tokens_details":{"image_tokens":9,"text_tokens":1,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}}}}`
	for _, tc := range []struct {
		name           string
		proof          []int
		upstream, body string
		wantPending    bool
	}{
		{"exact channel proof", []int{2}, source + "-hc", receipt, false},
		{"without proof", nil, source + "-hc", receipt, true},
		{"proof for other channel", []int{7}, source + "-hc", receipt, true},
		{"wrong model", []int{2}, "gpt-6.2-sol-hc", receipt, true},
		{"zero TTL details still Responses only", []int{2}, source + "-hc", responsesOnlyTTL, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := multimodalReceiptInfo(2, "https://ai.yunxinapi.com/hub", source, tc.upstream, types.RelayFormatOpenAI)
			info.ZTAPIPublicationSnapshot.VisionInlineInputChannelIDs = tc.proof
			usage := ObserveZTAPIOpenAIUsage(nil, info, []byte(tc.body))
			result := ValidateZTAPIUsageDimensions(nil, info, usage)
			require.Equal(t, tc.wantPending, result.Pending, "%+v", result)
			if !tc.wantPending {
				require.EqualValues(t, 10, usageDimension(t, result, "input_tokens").Quantity)
				require.Len(t, result.Dimensions, 2)
			}
		})
	}
}

func TestMultimodalReceiptImageDetailsCannotRegressInStream(t *testing.T) {
	const source = "gpt-6.2-sol"
	info := multimodalReceiptInfo(2, "https://ai.yunxinapi.com/hub", source, source+"-hc", types.RelayFormatOpenAIResponses)
	info.IsStream = true
	first := []byte(`{"response":{"usage":{"input_tokens":10,"output_tokens":1,"total_tokens":11,"input_tokens_details":{"image_tokens":9,"text_tokens":1}}}}`)
	next := []byte(`{"response":{"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"image_tokens":8,"text_tokens":2}}}}`)
	require.NotNil(t, ObserveZTAPIOpenAIUsage(nil, info, first))
	require.Nil(t, ObserveZTAPIOpenAIUsage(nil, info, next))
	require.Contains(t, info.ZTAPIMetering.UsageIntegrityReasons, "usage_snapshot_conflict")
}

func TestEmbeddedClaudeMultimodalReceiptPreservesInputAndCacheCharges(t *testing.T) {
	const source = "claude-opus-4-8"
	const host = "https://www.xcloudtoken.com"
	const receipt = `"billing_usage":{"source":"claude_messages","semantic":"anthropic","claude_usage":{"input_tokens":50,"cache_read_input_tokens":20,"cache_creation_input_tokens":30,"output_tokens":2}}`
	for _, tc := range []struct {
		name, fields string
		channel      int
		wantInput    int64
	}{
		{"exclusive input", `,"prompt_tokens":50,"completion_tokens":2,"total_tokens":52,"prompt_tokens_details":{"image_tokens":45,"text_tokens":5}`, 4, 50},
		{"inclusive input", `,"input_tokens":100,"output_tokens":2,"total_tokens":102,"input_tokens_details":{"image_tokens":45,"text_tokens":5,"cached_tokens":20,"cache_write_tokens":30}`, 6, 50},
		{"wrong channel", `,"prompt_tokens":50,"completion_tokens":2,"total_tokens":52,"prompt_tokens_details":{"image_tokens":45,"text_tokens":5}`, 7, 0},
		{"uncached split overflow", `,"input_tokens":100,"output_tokens":2,"total_tokens":102,"input_tokens_details":{"image_tokens":45,"text_tokens":6}`, 4, 0},
		{"cross-detail conflict", `,"input_tokens":100,"output_tokens":2,"total_tokens":102,"input_tokens_details":{"image_tokens":45,"text_tokens":5},"prompt_tokens_details":{"text_tokens":0}`, 4, 0},
		{"native media fields unverified", `,"input_tokens":100,"output_tokens":2,"total_tokens":102,"input_tokens_details":{"image_tokens":45,"text_tokens":5,"audio_tokens":1}`, 4, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := multimodalReceiptInfo(tc.channel, host, source, source, types.RelayFormatOpenAI)
			usage := ObserveZTAPIOpenAIUsage(nil, info, []byte(`{"usage":{`+receipt+tc.fields+`}}`))
			result := ValidateZTAPIUsageDimensions(nil, info, usage)
			require.Equal(t, tc.wantInput == 0, result.Pending, "%+v", result)
			if tc.wantInput > 0 {
				require.EqualValues(t, 100, usage.PromptTokens)
				require.Equal(t, tc.wantInput, usageDimension(t, result, "input_tokens").Quantity)
				require.EqualValues(t, 20, usageDimension(t, result, "cache_read").Quantity)
				require.EqualValues(t, 30, usageDimension(t, result, "cache_write").Quantity)
				require.EqualValues(t, 2, usageDimension(t, result, "output_tokens").Quantity)
			}
		})
	}
}

func TestDeclaredVisionFamiliesWithFrozenTierInChat(t *testing.T) {
	for _, tc := range []struct{ source, public, upstream string }{
		{"gpt-6.2-sol", "zt-gpt-6.2-sol", "gpt-6.2-sol-hc"},
		{"claude-haiku-5-5", "zt-claude-haiku-5.5", "claude-haiku-5-5-hc"},
		{"kimi-k3", "zt-kimi-k3", "kimi-k3-prime"},
		{"kimi-k3.1-pro", "zt-kimi-k3.1-pro", "kimi-k3.1-pro-prime"},
		{"glm-5.3", "zt-glm-5.3", "glm-5.3"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			info := multimodalReceiptInfo(2, "https://ai.yunxinapi.com/hub", tc.source, tc.upstream, types.RelayFormatOpenAI)
			snapshot := info.ZTAPIPublicationSnapshot
			snapshot.PublicName = tc.public
			snapshot.SaleUSD = nil
			snapshot.TokenPriceRulesJSON = `[{"conditions":[],"sale":{"input_tokens":"2","output_tokens":"4","cache_read":"0.1","cache_write":"1.5"}}]`
			raw := []byte(`{"usage":{"prompt_tokens":100,"completion_tokens":3,"total_tokens":103,"prompt_tokens_details":{"cached_tokens":20,"cache_write_tokens":5,"image_tokens":45,"text_tokens":30}}}`)
			usage := ObserveZTAPIOpenAIUsage(nil, info, raw)
			require.NotNil(t, usage)
			tier, _, err := SelectZTAPIFrozenTokenTier(snapshot, usage)
			require.NoError(t, err)
			info.ZTAPIPublicationSnapshot = tier
			result := ValidateZTAPIUsageDimensions(nil, info, usage)
			require.False(t, result.Pending, "%+v", result)
			require.EqualValues(t, 75, usageDimension(t, result, "input_tokens").Quantity)
			require.EqualValues(t, 20, usageDimension(t, result, "cache_read").Quantity)
			require.EqualValues(t, 5, usageDimension(t, result, "cache_write").Quantity)
		})
	}
}

func TestDeclaredVisionKeepsExplicitTierImageRate(t *testing.T) {
	info := multimodalReceiptInfo(2, "https://ai.yunxinapi.com/hub", "glm-5.3", "glm-5.3", types.RelayFormatOpenAI)
	snapshot := info.ZTAPIPublicationSnapshot
	snapshot.BillingDimensions = append(snapshot.BillingDimensions, "image_input_tokens")
	snapshot.SaleUSD = nil
	snapshot.TokenPriceRulesJSON = `[{"conditions":[],"sale":{"input_tokens":"2","output_tokens":"4","cache_read":"0.1","cache_write":"1.5","image_input_tokens":"9"}}]`
	raw := []byte(`{"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13,"prompt_tokens_details":{"image_tokens":7,"text_tokens":3}}}`)
	usage := ObserveZTAPIOpenAIUsage(nil, info, raw)
	require.NotNil(t, usage)
	tier, _, err := SelectZTAPIFrozenTokenTier(snapshot, usage)
	require.NoError(t, err)
	info.ZTAPIPublicationSnapshot = tier
	result := ValidateZTAPIUsageDimensions(nil, info, usage)
	require.False(t, result.Pending, "%+v", result)
	require.EqualValues(t, 3, usageDimension(t, result, "input_tokens").Quantity)
	require.EqualValues(t, 7, usageDimension(t, result, "image_input_tokens").Quantity)
}

func TestDeclaredVisionNeverFoldsIncompletePartitionOrMixedOutput(t *testing.T) {
	for _, tc := range []struct {
		name, details string
	}{
		{"short partition", `"prompt_tokens_details":{"image_tokens":4,"text_tokens":5}`},
		{"zero conflicts with partition", `"prompt_tokens_details":{"image_tokens":4,"text_tokens":0}`},
		{"other output alias", `"prompt_tokens_details":{"image_tokens":7,"text_tokens":3},"completion_tokens_details":{"text_tokens":2},"output_tokens_details":{"audio_tokens":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := multimodalReceiptInfo(2, "https://ai.yunxinapi.com/hub", "gpt-6.2-sol", "gpt-6.2-sol-hc", types.RelayFormatOpenAI)
			raw := []byte(`{"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13,` + tc.details + `}}`)
			usage := ObserveZTAPIOpenAIUsage(nil, info, raw)
			require.True(t, ValidateZTAPIUsageDimensions(nil, info, usage).Pending)
		})
	}
}
