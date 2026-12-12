package service

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestZTAPIPendingObservedQuantitiesConserveBuckets(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		valid bool
	}{
		{`{"input_tokens":32,"output_tokens":8,"total_tokens":40,"input_tokens_details":{"cached_tokens":20},"output_tokens_details":{"reasoning_tokens":3}}`, true},
		{`{"input_tokens":32,"prompt_tokens":31,"output_tokens":8,"total_tokens":40}`, false},
		{`{"input_tokens":32,"output_tokens":8,"total_tokens":39}`, false},
		{`{"input_tokens":32,"output_tokens":8,"total_tokens":40,"input_tokens_details":{"cached_tokens":33}}`, false},
		{`{"input_tokens":32,"output_tokens":8,"total_tokens":40,"server_tool_use":{"tool_search":1}}`, false},
		{`{"input_tokens":32,"output_tokens":8,"total_tokens":40,"output_tokens_details":{"reasoning_tokens":9}}`, false},
		{`{"input_tokens":32,"input_tokens":32,"output_tokens":8,"total_tokens":40}`, false},
	} {
		o := &types.ZTAPIUnverifiedUsageObservation{Location: "stream", Reason: "usage_incomplete", RawUsage: []byte(tc.raw), RawUsageSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(tc.raw)))}
		quantities, _, ok := ztapiObservedPendingQuantities(&types.ZTAPIMeteringEvidence{UpstreamProtocol: "openai_responses", UnverifiedUsage: o})
		require.Equal(t, tc.valid, ok, tc.raw)
		if ok {
			require.Len(t, quantities, 3)
			require.EqualValues(t, 12, quantities[0].Quantity)
			require.EqualValues(t, 8, quantities[1].Quantity)
			require.EqualValues(t, 20, quantities[2].Quantity)
		}
		o.RawUsageSHA256 = "different"
		_, _, ok = ztapiObservedPendingQuantities(&types.ZTAPIMeteringEvidence{UpstreamProtocol: "openai_responses", UnverifiedUsage: o})
		require.False(t, ok)
	}
}
