package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWorkbenchHDVisionReceiptSurvivesPriceSync(t *testing.T) {
	const modelName = "zt-claude-opus-5.5"
	e := ZTAPIWorkbenchExecution{Role: "project", SourceModel: "claude-opus-5-5", UpstreamModel: "claude-opus-5-5-hc",
		ClientProtocol: "messages", UpstreamProtocol: "chat-completions", PriceSourceID: 1914, PriceSourceVersion: 2,
		ReceiptSHA256: strings.Repeat("b", 64), ImageInputs: ZTAPIWorkbenchInlineImageInputs,
		MaxInputTokensPerImage: 6656, ImageReceiptSHA256: "09d41b9982a8f0d89cca5cffea34a3aa74f2d3a91dcbcb3c7e5de3ad60d39fb3"}
	require.True(t, ApprovedWorkbenchVisionReceipt(modelName, 2, 1659, 13, e))
	e.PriceSourceID, e.PriceSourceVersion = 1915, 3
	require.True(t, ApprovedWorkbenchVisionReceipt(modelName, 2, 1665, 14, e))
	larger := e
	larger.MaxInputTokensPerImage = ZTAPIWorkbenchMaxInputTokensPerImage
	require.True(t, ApprovedWorkbenchVisionReceipt(modelName, 2, 1665, 14, larger))
	require.False(t, ApprovedWorkbenchVisionReceipt("zt-claude-opus-5.6", 2, 1665, 14, e))
	require.False(t, ApprovedWorkbenchVisionReceipt(modelName, 4, 1665, 14, e))
	for name, mutate := range map[string]func(*ZTAPIWorkbenchExecution){
		"below floor":     func(e *ZTAPIWorkbenchExecution) { e.MaxInputTokensPerImage-- },
		"above maximum":   func(e *ZTAPIWorkbenchExecution) { e.MaxInputTokensPerImage = ZTAPIWorkbenchMaxInputTokensPerImage + 1 },
		"wrong receipt":   func(e *ZTAPIWorkbenchExecution) { e.ImageReceiptSHA256 = strings.Repeat("c", 64) },
		"probe body":      func(e *ZTAPIWorkbenchExecution) { e.ImageProbeBodySHA256 = strings.Repeat("c", 64) },
		"probe execution": func(e *ZTAPIWorkbenchExecution) { e.rc39VisionBatchID = ZTAPIWorkbenchRC40VisionBatchID },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := e
			mutate(&candidate)
			require.False(t, ApprovedWorkbenchVisionReceipt(modelName, 2, 1665, 14, candidate))
		})
	}
	e.ImageInputs, e.ImageReceiptSHA256, e.MaxInputTokensPerImage = "", "", 0
	require.True(t, ApprovedWorkbenchVisionReceipt(modelName, 2, 1665, 14, e), "text pin is unchanged")
}

func TestWorkbenchNewVisionRouteRequiresIndependentCanonicalDigest(t *testing.T) {
	const public = "zt-claude-sonnet-5.5"
	e := ZTAPIWorkbenchExecution{Role: "project", SourceModel: "claude-sonnet-5-5", UpstreamModel: "claude-sonnet-5-5",
		ClientProtocol: "messages", UpstreamProtocol: "messages", ReceiptSHA256: strings.Repeat("a", 64),
		ImageInputs: ZTAPIWorkbenchInlineImageInputs, MaxInputTokensPerImage: 6656, ImageReceiptSHA256: strings.Repeat("b", 64)}
	require.True(t, ApprovedWorkbenchVisionReceipt(public, 4, 1, 1, e))
	for _, bad := range []string{"", e.ReceiptSHA256, strings.Repeat("B", 64), strings.Repeat("0", 64),
		strings.Repeat("b", 63), strings.Repeat("g", 64)} {
		candidate := e
		candidate.ImageReceiptSHA256 = bad
		require.False(t, ApprovedWorkbenchVisionReceipt(public, 4, 1, 1, candidate), "%q", bad)
	}
	e.ReceiptSHA256 = strings.Repeat("0", 64)
	require.False(t, ApprovedWorkbenchVisionReceipt(public, 4, 1, 1, e))
}

func TestWorkbenchSonnetRC39ProbeRemainsOnOriginalExactRoute(t *testing.T) {
	now := time.Now()
	budget, ok := ZTAPIWorkbenchPilotWalletQuota(ZTAPIWorkbenchRC39VisionMaxNanoU)
	require.True(t, ok)
	p := ZTAPIWorkbenchPilotPolicy{BatchID: ZTAPIWorkbenchRC39VisionBatchID, PolicySHA256: strings.Repeat("a", 64),
		ExpiresAt: now.Add(time.Minute).Unix(), MaxRequests: 1, BudgetQuota: budget, UserID: 1, QAGroup: "test",
		ChannelID: 4, PublicModel: "zt-claude-sonnet-5.5", Native: true, WirePath: ZTAPIWorkbenchMessagesPath,
		UpstreamModel: "claude-sonnet-5-5", SourceModel: "claude-sonnet-5-5", UpstreamOrigin: ZTAPIWorkbenchXcloudOrigin,
		CredentialSHA256: strings.Repeat("b", 64), ProbeBodySHA256: strings.Repeat("c", 64), RC39VisionMetering: true}
	e := ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "messages", UpstreamProtocol: "messages",
		SourceModel: p.SourceModel, UpstreamModel: p.UpstreamModel, PinnedChannelID: p.ChannelID, ReceiptSHA256: strings.Repeat("d", 64),
		ImageInputs: ZTAPIWorkbenchInlineImageInputs, ImageProbeBodySHA256: p.ProbeBodySHA256, MaxInputTokensPerImage: 6656}
	bound, family, ok := p.BindRC39VisionExecution(e, now)
	require.True(t, ok)
	require.Equal(t, ZTAPIProviderAnthropic, family)
	require.True(t, bound.UsesInlineImages())
	require.False(t, ApprovedWorkbenchVisionReceipt(p.PublicModel, p.ChannelID, 1, 1, bound))
	for _, mutate := range []func(*ZTAPIWorkbenchExecution){
		func(e *ZTAPIWorkbenchExecution) { e.ImageProbeBodySHA256 = strings.Repeat("e", 64) },
		func(e *ZTAPIWorkbenchExecution) { e.ImageReceiptSHA256 = strings.Repeat("b", 64) },
		func(e *ZTAPIWorkbenchExecution) { e.PinnedChannelID = 2 },
		func(e *ZTAPIWorkbenchExecution) { e.UpstreamProtocol = "chat-completions" },
	} {
		candidate := e
		mutate(&candidate)
		_, _, ok := p.BindRC39VisionExecution(candidate, now)
		require.False(t, ok)
	}
	p.ChannelID, p.UpstreamOrigin, p.UpstreamModel, p.WirePath = 2, ZTAPIWorkbenchOpusBetaOrigin, "claude-sonnet-5-5-hc", ZTAPIWorkbenchHubChatPath
	e.PinnedChannelID, e.UpstreamProtocol, e.UpstreamModel = p.ChannelID, "chat-completions", p.UpstreamModel
	_, _, ok = p.BindRC39VisionExecution(e, now)
	require.False(t, ok, "live channel 2 alternate must not enroll an RC39 probe")
}
