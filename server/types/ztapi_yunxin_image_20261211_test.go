package types

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestZTAPIYunxinImageProtocol20261211(t *testing.T) {
	for _, model := range []string{"gpt-image-2", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst"} {
		sealed, raw, err := BuildZTAPIYunxinImageProtocol20261211(model)
		require.NoError(t, err)
		parsed, canonical, err := ParseZTAPIImageProtocolContract(raw)
		require.NoError(t, err)
		require.Equal(t, raw, canonical)
		require.Equal(t, sealed, parsed)
		require.True(t, IsZTAPIYunxinImageUsageProtocol(parsed))
		require.Equal(t, model+"-hc", parsed.UpstreamModel)
		require.Equal(t, []string{"1024x1024"}, parsed.Capabilities.Sizes)
		require.Equal(t, 1, parsed.Capabilities.MaxCount)
		require.False(t, parsed.Capabilities.SupportsEdits)
		require.Nil(t, parsed.Edit)
		parsed.UpstreamModel = "unreviewed-hc"
		_, _, err = SealZTAPIImageProtocolContract(parsed)
		require.Error(t, err)
	}
	_, _, err := BuildZTAPIYunxinImageProtocol20261211("gpt-image-unreviewed")
	require.Error(t, err)
}
