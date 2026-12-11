package helper

import (
	"testing"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestZTAPICodexClaude55ReasoningPassesValidationButIsNotForwardedToChat(t *testing.T) {
	for _, source := range []string{"claude-opus-5-5", "claude-sonnet-5-5"} {
		t.Run(source, func(t *testing.T) {
			info := &relaycommon.RelayInfo{ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{SourceModel: source}}
			request := &dto.OpenAIResponsesRequest{Reasoning: &dto.Reasoning{Effort: "low"}}
			require.NoError(t, ValidateAndNormalizeZTAPIReasoningEffort(info, request))
			out, err := ValidateAndNormalizeZTAPIReasoningJSON(info, []byte(`{"reasoning":{"effort":"low"}}`), types.RelayFormatOpenAIResponses)
			require.NoError(t, err)
			require.JSONEq(t, `{"reasoning":{"effort":"low"}}`, string(out))
			out, err = ValidateAndNormalizeZTAPIReasoningJSON(info, []byte(`{"max_tokens":64,"reasoning_effort":"low","thinking":{"type":"enabled"},"reasoning":{"effort":"low"},"enable_thinking":true}`), types.RelayFormatOpenAI)
			require.NoError(t, err)
			require.JSONEq(t, `{"max_tokens":4096}`, string(out))
			request.Reasoning.Effort = "ultra"
			require.NoError(t, ValidateAndNormalizeZTAPIReasoningEffort(info, request))
			require.Nil(t, request.Reasoning)
			require.True(t, info.ReasoningEffortDropped)
		})
	}
}

func TestZTAPIClaude47And5xStripCustomSamplingParametersAcrossWireFormats(t *testing.T) {
	for _, source := range []string{
		"claude-haiku-5-5",
		"claude-sonnet-5",
		"claude-sonnet-5-5",
		"claude-opus-5",
		"claude-opus-5-5",
		"claude-fable-5",
		"claude-fable-5-1",
		"claude-fable-5-2",
		"claude-opus-4-7",
		"claude-opus-4-8",
	} {
		t.Run(source, func(t *testing.T) {
			info := &relaycommon.RelayInfo{ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{SourceModel: source}}
			for _, format := range []types.RelayFormat{
				types.RelayFormatOpenAI,
				types.RelayFormatClaude,
				types.RelayFormatOpenAIResponses,
			} {
				out, err := ValidateAndNormalizeZTAPIReasoningJSON(info, []byte(`{"max_tokens":1024,"temperature":0,"top_p":0.9,"top_k":40}`), format)
				require.NoError(t, err)
				want := `{"max_tokens":1024}`
				if format == types.RelayFormatOpenAI {
					want = `{"max_tokens":4096}`
				}
				require.JSONEq(t, want, string(out))
			}
		})
	}

	// Claude 4.5 / 4.6 non-thinking models continue to honor caller temperature.
	for _, legacy := range []string{"claude-haiku-4-5-20251001", "claude-sonnet-4-6", "claude-opus-4-6"} {
		info := &relaycommon.RelayInfo{ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{SourceModel: legacy}}
		out, err := ValidateAndNormalizeZTAPIReasoningJSON(info, []byte(`{"max_tokens":1024,"temperature":0.2,"top_p":0.9}`), types.RelayFormatClaude)
		require.NoError(t, err)
		require.JSONEq(t, `{"max_tokens":1024,"temperature":0.2,"top_p":0.9}`, string(out))
	}
}
