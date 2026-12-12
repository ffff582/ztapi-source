package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorkbenchJointRouteMatrix(t *testing.T) {
	// The 29 published identities in the offline HK snapshot, plus the Sonnet
	// alternate and the six authorized future route specs.
	routes := []struct {
		public, source, upstream, client, supplier, family string
		channel                                            int
		imageFloor                                         int
	}{
		{"zt-claude-fable-5", "claude-fable-5", "claude-fable-5-hc", "messages", "chat-completions", ZTAPIProviderAnthropic, 2, 6656},
		{"zt-claude-fable-5-1", "claude-fable-5-1", "claude-fable-5-1", "messages", "chat-completions", ZTAPIProviderAnthropic, 4, 6656},
		{"zt-claude-fable-5-2", "claude-fable-5-2", "claude-fable-5-2", "messages", "messages", ZTAPIProviderAnthropic, 4, 6656},
		{"zt-claude-haiku-4.5", "claude-haiku-4-5-20251001", "claude-haiku-4-5-20251001-hc", "messages", "chat-completions", ZTAPIProviderAnthropic, 2, 6656},
		{"zt-claude-haiku-5.5", "claude-haiku-5-5", "claude-haiku-5-5", "messages", "messages", ZTAPIProviderAnthropic, 4, 6656},
		{"zt-claude-opus-4.6", "claude-opus-4-6", "claude-opus-4-6-hc", "messages", "chat-completions", ZTAPIProviderAnthropic, 2, 6656},
		{"zt-claude-opus-4.7", "claude-opus-4-7", "claude-opus-4-7-hc", "messages", "chat-completions", ZTAPIProviderAnthropic, 2, 6656},
		{"zt-claude-opus-4.8", "claude-opus-4-8", "claude-opus-4-8-hc", "messages", "chat-completions", ZTAPIProviderAnthropic, 2, 6656},
		{"zt-claude-opus-5", "claude-opus-5", "claude-opus-5-hc", "messages", "chat-completions", ZTAPIProviderAnthropic, 2, 6656},
		{"zt-claude-opus-5.5", "claude-opus-5-5", "claude-opus-5-5-hc", "messages", "chat-completions", ZTAPIProviderAnthropic, 2, 6656},
		{"zt-claude-sonnet-4.6", "claude-sonnet-4-6", "claude-sonnet-4-6-hc", "messages", "chat-completions", ZTAPIProviderAnthropic, 2, 6656},
		{"zt-claude-sonnet-5", "claude-sonnet-5", "claude-sonnet-5-hc", "messages", "chat-completions", ZTAPIProviderAnthropic, 2, 6656},
		{"zt-claude-sonnet-5.5", "claude-sonnet-5-5", "claude-sonnet-5-5", "messages", "messages", ZTAPIProviderAnthropic, 4, 6656},
		{"zt-deepseek-v4-flash", "deepseek-v4-flash", "deepseek-v4-flash", "responses", "responses", ZTAPIProviderDeepSeek, 2, 0},
		{"zt-deepseek-v4-pro", "deepseek-v4-pro", "deepseek-v4-pro", "responses", "responses", ZTAPIProviderDeepSeek, 2, 0},
		{"zt-deepseek-v4.1-flash", "deepseek-v4.1-flash", "deepseek-v4.1-flash", "responses", "responses", ZTAPIProviderDeepSeek, 8, 0},
		{"zt-glm-5", "glm-5", "glm-5", "responses", "chat-completions", ZTAPIProviderGLM, 2, 0},
		{"zt-glm-5.1", "glm-5.1", "glm-5.1", "responses", "chat-completions", ZTAPIProviderGLM, 2, 0},
		{"zt-glm-5.3", "glm-5.3", "glm-5.3", "responses", "responses", ZTAPIProviderGLM, 2, 0},
		{"zt-gpt-5.6-luna", "gpt-5.6-luna", "gpt-5.6-luna-hc", "responses", "responses", ZTAPIProviderOpenAI, 2, 12288},
		{"zt-gpt-6-astra", "gpt-6-astra", "gpt-6-astra-hc", "responses", "responses", ZTAPIProviderOpenAI, 2, 12288},
		{"zt-gpt-6-sol", "gpt-6-sol", "gpt-6-sol-hc", "responses", "responses", ZTAPIProviderOpenAI, 2, 12288},
		{"zt-gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol-hc", "responses", "responses", ZTAPIProviderOpenAI, 2, 4784},
		{"zt-gpt-6.1-terra", "gpt-6.1-terra", "gpt-6.1-terra", "responses", "responses", ZTAPIProviderOpenAI, 7, 12288},
		{"zt-gpt-6.2-astra", "gpt-6.2-astra", "gpt-6.2-astra", "responses", "responses", ZTAPIProviderOpenAI, 7, 12288},
		{"zt-gpt-6.2-sol", "gpt-6.2-sol", "gpt-6.2-sol", "responses", "responses", ZTAPIProviderOpenAI, 7, 12288},
		{"zt-kimi-k2.5", "kimi-k2.5", "kimi-k2.5", "responses", "chat-completions", ZTAPIProviderMoonshot, 2, 8192},
		{"zt-kimi-k2.6", "kimi-k2.6", "kimi-k2.6", "responses", "chat-completions", ZTAPIProviderMoonshot, 2, 0},
		{"zt-kimi-k2.7-code", "kimi-k2.7-code", "kimi-k2.7-code", "responses", "chat-completions", ZTAPIProviderMoonshot, 2, 0},
		{"zt-claude-sonnet-5.5", "claude-sonnet-5-5", "claude-sonnet-5-5-hc", "messages", "chat-completions", ZTAPIProviderAnthropic, 2, 6656},
		{"zt-gemini-3-flash-preview", "gemini-3-flash-preview", "gemini-3-flash-preview", "responses", "chat-completions", ZTAPIProviderGoogle, 2, 12288},
		{"zt-gemini-3.1-pro-preview", "gemini-3.1-pro-preview", "gemini-3.1-pro-preview", "responses", "chat-completions", ZTAPIProviderGoogle, 2, 12288},
		{"zt-gemini-3.5-flash", "gemini-3.5-flash", "gemini-3.5-flash", "responses", "chat-completions", ZTAPIProviderGoogle, 2, 12288},
		{"zt-gemini-4-neon", "gemini-4-neon", "gemini-4-neon", "responses", "chat-completions", ZTAPIProviderGoogle, 4, 12288},
		{"zt-qwen-3.7-max", "qwen3.7-max", "qwen3.7-max", "responses", "chat-completions", ZTAPIProviderQwen, 2, 12288},
		{"zt-qwen-3.8-max", "qwen3.8-max", "qwen3.8-max", "responses", "chat-completions", ZTAPIProviderQwen, 2, 12288},
	}
	for _, r := range routes {
		t.Run(r.public+"/"+r.supplier, func(t *testing.T) {
			origin := ZTAPIWorkbenchXcloudOrigin
			if r.channel == 2 {
				origin = ZTAPIWorkbenchOpusBetaOrigin
			}
			pin := func(channel int, host, client, supplier, source, upstream string, image bool) (string, bool) {
				return ApprovedJointPlatformPin(r.public, channel, host, client, supplier, source, upstream, image)
			}
			family, ok := pin(r.channel, origin, r.client, r.supplier, r.source, r.upstream, r.imageFloor != 0)
			require.True(t, ok)
			require.Equal(t, r.family, family)
			_, ok = pin(r.channel, origin, r.client, r.supplier, r.source, r.upstream, false)
			require.Equal(t, r.public != "zt-gpt-6.1-sol", ok)
			_, ok = pin(r.channel, origin, r.client, r.supplier, r.source, r.upstream, true)
			require.Equal(t, r.imageFloor != 0, ok)
			wrongChannel := 4
			if r.channel == 4 {
				wrongChannel = 2
			}
			for _, bad := range []struct {
				channel                                  int
				host, client, supplier, source, upstream string
			}{
				{wrongChannel, origin, r.client, r.supplier, r.source, r.upstream},
				{r.channel, "https://route.invalid", r.client, r.supplier, r.source, r.upstream},
				{r.channel, origin, "chat-completions", r.supplier, r.source, r.upstream},
				{r.channel, origin, r.client, "unknown-protocol", r.source, r.upstream},
				{r.channel, origin, r.client, r.supplier, r.source + "-other", r.upstream},
				{r.channel, origin, r.client, r.supplier, r.source, r.upstream + "-other"},
			} {
				_, ok := pin(bad.channel, bad.host, bad.client, bad.supplier, bad.source, bad.upstream, r.imageFloor != 0)
				require.False(t, ok, "%+v", bad)
			}
			if r.imageFloor != 0 && (r.public == "zt-claude-sonnet-5.5" || r.public == "zt-kimi-k2.5" ||
				strings.HasPrefix(r.public, "zt-gemini-") || strings.HasPrefix(r.public, "zt-qwen-") ||
				r.public == "zt-gpt-5.6-luna" || r.public == "zt-gpt-6-astra" || r.public == "zt-gpt-6-sol") {
				e := ZTAPIWorkbenchExecution{
					Role: "project", ClientProtocol: r.client, UpstreamProtocol: r.supplier,
					SourceModel: r.source, UpstreamModel: r.upstream, PinnedChannelID: r.channel,
					ImageInputs: ZTAPIWorkbenchInlineImageInputs, MaxInputTokensPerImage: r.imageFloor,
					ReceiptSHA256: strings.Repeat("a", 64), ImageReceiptSHA256: strings.Repeat("b", 64),
				}
				family, ok := ApprovedJointPlatformExecutionPin(r.public, r.channel, origin, e)
				require.True(t, ok)
				require.Equal(t, r.family, family)
				require.True(t, ApprovedWorkbenchVisionReceipt(r.public, r.channel, 1, 1, e))
				e.MaxInputTokensPerImage--
				require.False(t, ApprovedWorkbenchVisionReceipt(r.public, r.channel, 1, 1, e))
			}
		})
	}
}

func TestWorkbenchResponsesBridgeKimiImagesStayOnK25(t *testing.T) {
	for _, source := range []string{"kimi-k2.5", "kimi-k2.6", "kimi-k2.7-code"} {
		t.Run(source, func(t *testing.T) {
			e := ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "chat-completions",
				SourceModel: source, UpstreamModel: source, PinnedChannelID: 2, ReceiptSHA256: strings.Repeat("a", 64)}
			require.True(t, e.UsesBridgedResponsesViaChat())
			e.ImageInputs, e.MaxInputTokensPerImage, e.ImageReceiptSHA256 = ZTAPIWorkbenchInlineImageInputs, 8192, strings.Repeat("b", 64)
			require.Equal(t, source == "kimi-k2.5", e.UsesBridgedResponsesViaChat())
			_, ok := ApprovedJointPlatformExecutionPin("zt-"+source, 2, ZTAPIWorkbenchOpusBetaOrigin, e)
			require.Equal(t, source == "kimi-k2.5", ok)
			e.PinnedChannelID = 4
			_, ok = ApprovedJointPlatformExecutionPin("zt-"+source, 2, ZTAPIWorkbenchOpusBetaOrigin, e)
			require.False(t, ok)
		})
	}
}
