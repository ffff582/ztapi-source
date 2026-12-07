package common

import (
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestZTAPIKimiK25MultimodalImageInputUsesFlatInputQuote(t *testing.T) {
	info := quotedUsageInfo()
	info.ZTAPIPublicationSnapshot.SourceModel = "kimi-k2.5"
	info.ZTAPIPublicationSnapshot.PublicName = "zt-kimi-k2.5"
	result := ValidateZTAPIUsageDimensions(nil, info, &dto.Usage{
		PromptTokens:     4255,
		CompletionTokens: 72,
		PromptTokensDetails: dto.InputTokenDetails{
			TextTokens:  28,
			ImageTokens: 4227,
		},
	})
	require.False(t, result.Pending)
	require.Empty(t, result.MissingDimensions)
	require.Equal(t, int64(4255), usageDimension(t, result, "input_tokens").Quantity)
	require.Equal(t, int64(72), usageDimension(t, result, "output_tokens").Quantity)
}

func TestZTAPIXcloudChannel6And8ResponsesZeroCacheWriteDetailsAllowed(t *testing.T) {
	for _, chID := range []int{6, 7, 8} {
		info := &RelayInfo{
			RelayFormat: types.RelayFormatOpenAIResponses,
			ChannelMeta: &ChannelMeta{
				ChannelId:         chID,
				ChannelBaseUrl:    "https://www.xcloudtoken.com",
				UpstreamModelName: "gpt-6-sol",
			},
			ZTAPIPublicationSnapshot: &ZTAPIPublicationSnapshot{
				PublicName:  "zt-gpt-6-sol",
				SourceModel: "gpt-6-sol",
			},
		}
		raw := []byte(`{"response":{"usage":{"input_tokens":120,"output_tokens":30,"total_tokens":150,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}},"output_tokens_details":{"reasoning_tokens":0}}}}`)
		u := ObserveZTAPIOpenAIUsage(nil, info, raw)
		require.NotNil(t, u, "channel %d should accept verified zero cache_write_tokens_details", chID)
	}
}

func TestZTAPIHealthCollectorRecognizesResponsesCustomAndBuiltInToolCalls(t *testing.T) {
	sse := "event: response.output_item.added\n" +
		`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"ct_1","type":"custom_tool_call","name":"apply_patch","input":""}}` + "\n\n" +
		"event: response.custom_tool_call_input.delta\n" +
		`data: {"type":"response.custom_tool_call_input.delta","item_id":"ct_1","output_index":0,"delta":"*** Begin Patch\n*** End Patch"}` + "\n\n" +
		"event: response.completed\n" +
		`data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"id":"rs_1","type":"reasoning","summary":[]},{"id":"ct_1","type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch\n*** End Patch"}],"usage":{"input_tokens":100,"output_tokens":985,"total_tokens":1085}}}` + "\n\n"
	out := healthFixture(t, "responses", "real", sse, true, 200)
	require.Equal(t, "success", out.Result)
	require.Equal(t, "valid_output", out.Reason)
	require.True(t, out.HasTool)
}
