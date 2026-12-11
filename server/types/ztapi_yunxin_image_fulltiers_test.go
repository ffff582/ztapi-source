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

func TestZTAPIYunxinImageMultiRefProtocol(t *testing.T) {
	for _, source := range []string{"gpt-image-2", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst"} {
		t.Run(source, func(t *testing.T) {
			single, singleRaw, err := BuildZTAPIYunxinImageFullTierProtocol20261211(source)
			require.NoError(t, err)
			multi, raw, err := BuildZTAPIYunxinImageMultiRefProtocol20261211(source)
			require.NoError(t, err)
			require.Equal(t, single.Version, multi.Version)
			require.NotEqual(t, single.EvidenceHash, multi.EvidenceHash)
			require.Equal(t, single.Capabilities, multi.Capabilities)
			require.Equal(t, []string{"image/jpeg", "image/png", "image/webp"}, multi.Edit.AllowedMimeTypes)
			require.EqualValues(t, 10, multi.Edit.MaxInputFiles)
			require.EqualValues(t, 20<<20, multi.Edit.MaxInputBytes)
			require.EqualValues(t, 100<<20, multi.Edit.MaxTotalInputBytes)
			for _, r := range multi.Reservations {
				require.Equal(t, 1, r.N)
				maxImageInput := "0"
				if r.Operation == "edit" {
					maxImageInput = "65536"
				}
				require.Equal(t, map[string]string{"text_input": "32000", "image_input": maxImageInput, "image_output": "8192"}, r.MaximumDimensions)
			}
			for _, frozen := range []string{singleRaw, raw} {
				_, canonical, parseErr := ParseZTAPIImageProtocolContract(frozen)
				require.NoError(t, parseErr)
				require.Equal(t, frozen, canonical)
			}
			for _, tamper := range []func(*ZTAPIImageProtocolContract){
				func(c *ZTAPIImageProtocolContract) { c.Edit.MaxInputFiles-- },
				func(c *ZTAPIImageProtocolContract) { c.Edit.MaxTotalInputBytes-- },
				func(c *ZTAPIImageProtocolContract) { c.Reservations[0].MaximumDimensions["image_input"] = "70000" },
			} {
				mutated := multi.Clone()
				mutated.EvidenceHash = ""
				tamper(&mutated)
				_, _, err := SealZTAPIImageProtocolContract(mutated)
				require.Error(t, err)
			}
		})
	}
}
