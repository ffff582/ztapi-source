package types

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestZTAPIYunxinImageFullTierProtocol(t *testing.T) {
	for _, source := range []string{"gpt-image-2", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst"} {
		t.Run(source, func(t *testing.T) {
			legacy, oldJSON, err := BuildZTAPIYunxinImageProtocol20261211(source)
			require.NoError(t, err)
			require.Equal(t, ZTAPIImageProtocolContractVersionV2, legacy.Version)
			require.False(t, legacy.Capabilities.SupportsEdits)
			full, raw, err := BuildZTAPIYunxinImageFullTierProtocol20261211(source)
			require.NoError(t, err)
			parsed, canonical, err := ParseZTAPIImageProtocolContract(raw)
			require.NoError(t, err)
			require.Equal(t, full, parsed)
			require.Equal(t, raw, canonical)
			require.NotEqual(t, oldJSON, raw)
			require.Equal(t, ZTAPIImageProtocolContractVersionV3, full.Version)
			require.Equal(t, source+"-hc", full.UpstreamModel)
			require.True(t, full.Capabilities.SupportsEdits)
			require.Len(t, full.Capabilities.RenderOptions, 9)
			require.Len(t, full.Reservations, 18)
			require.Equal(t, []string{"image/png"}, full.Edit.AllowedMimeTypes)
			for _, size := range []string{"1024x1024", "1024x1536", "1536x1024"} {
				for _, quality := range []string{"low", "medium", "high"} {
					for operation, imageIn := range map[string]string{"generation": "0", "edit": "16384"} {
						r, ok := full.FindReservationAuthority(ZTAPIImageSelector{Size: size, Quality: quality, ResponseFormat: "b64_json", N: 1, Operation: operation})
						require.True(t, ok)
						require.Equal(t, map[string]string{"text_input": "32000", "image_input": imageIn, "image_output": "8192"}, r.MaximumDimensions)
					}
				}
			}
			full.Edit.AllowedMimeTypes = append(full.Edit.AllowedMimeTypes, "image/jpeg")
			_, _, err = SealZTAPIImageProtocolContract(full)
			require.Error(t, err)
		})
	}
}
