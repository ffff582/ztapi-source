package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchPublishedContextOmitsUnknownCapacity(t *testing.T) {
	// The route matrix is broader than the evidence for publisher capacities.
	withoutPublisherContext := map[string]bool{
		"zt-gpt-5.6-luna": true, "zt-gpt-6-astra": true, "zt-gpt-6-sol": true,
		"zt-gemini-3-flash-preview": true, "zt-gemini-3.1-pro-preview": true,
		"zt-gemini-3.5-flash": true, "zt-gemini-4-neon": true,
		"zt-qwen-3.7-max": true, "zt-qwen-3.8-max": true,
	}
	require.Len(t, approvedJointWorkbenchRoutes, 29+6)
	for public, route := range approvedJointWorkbenchRoutes {
		tokens := WorkbenchPublishedContext(route.SourceModel)
		if withoutPublisherContext[public] {
			require.Zero(t, tokens, public)
		} else {
			require.Positive(t, tokens, public)
		}
	}
	require.Equal(t, 262144, WorkbenchPublishedContext("kimi-k2.5"))
	require.Equal(t, 200000, WorkbenchPublishedContext("claude-haiku-4-5-20251001"))
	require.Equal(t, 1050000, WorkbenchPublishedContext("gpt-6.1-sol"))
	require.Zero(t, WorkbenchPublishedContext("gpt-6.1-sol-unverified-variant"))
}
