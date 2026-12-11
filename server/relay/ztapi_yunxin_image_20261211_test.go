package relay

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestZTAPIYunxinImageNativeDispatchAndUsage20261211(t *testing.T) {
	service.InitTokenEncoders()
	var sample bytes.Buffer
	require.NoError(t, png.Encode(&sample, image.NewRGBA(image.Rect(0, 0, 4, 4))))
	png64 := base64.StdEncoding.EncodeToString(sample.Bytes())
	const usage = `{"input_tokens":128,"input_tokens_details":{"text_tokens":128,"image_tokens":0},"output_tokens":2058,"output_tokens_details":{"image_tokens":2058,"text_tokens":0},"total_tokens":2186}`
	for _, source := range []string{"gpt-image-2", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst"} {
		for name, test := range map[string]struct {
			path, receipt, base string
			pending, denied     bool
		}{
			"settlement":                      {"/v1/images/generations", usage, "https://ai.yunxinapi.com/hub", false, false},
			"missing usage":                   {"/v1/images/generations", "null", "https://ai.yunxinapi.com/hub", true, false},
			"inconsistent totals":             {"/v1/images/generations", strings.Replace(usage, `"total_tokens":2186`, `"total_tokens":0`, 1), "https://ai.yunxinapi.com/hub", true, false},
			"unverified cache":                {"/v1/images/generations", strings.Replace(usage, `"text_tokens":128`, `"text_tokens":128,"cached_tokens":5`, 1), "https://ai.yunxinapi.com/hub", true, false},
			"generation image input rejected": {"/v1/images/generations", strings.Replace(usage, `"text_tokens":128,"image_tokens":0`, `"text_tokens":127,"image_tokens":1`, 1), "https://ai.yunxinapi.com/hub", true, false},
			"edits rejected":                  {"/v1/images/edits", usage, "https://ai.yunxinapi.com/hub", false, true},
			"variations rejected":             {"/v1/images/variations", usage, "https://ai.yunxinapi.com/hub", false, true},
			"unexpected route":                {"/v1/images/generations", usage, "https://supplier.invalid/hub", false, true},
		} {
			t.Run(source+"/"+name, func(t *testing.T) {
				body := validManagedImageBody()
				body["quality"], body["response_format"] = "low", "b64_json"
				c, info := managedImageFixture(t, http.MethodPost, test.path, body)
				configureGPTImageFixture(t, info)
				contract, _, err := types.BuildZTAPIYunxinImageProtocol20261211(source)
				require.NoError(t, err)
				info.ZTAPIPublicationSnapshot.PricePolicy = types.ZTAPIYunxinImagePolicy20261211
				info.ZTAPIPublicationSnapshot.SourceModel = source
				info.ZTAPIPublicationSnapshot.ImageProtocolContract = &contract
				info.ChannelMeta = &relaycommon.ChannelMeta{ChannelId: 2, ChannelType: constant.ChannelTypeOpenAI, ApiType: constant.APITypeOpenAI, ChannelBaseUrl: test.base}
				dispatch, apiErr := PrepareZTAPIManagedImageDispatch(c, info)
				if test.denied {
					require.NotNil(t, apiErr)
					require.Equal(t, 400, apiErr.StatusCode)
					return
				}
				require.Nil(t, apiErr)
				require.Equal(t, "/v1/images/generations", dispatch.ProviderPath)
				require.JSONEq(t, fmt.Sprintf(`{"model":%q,"prompt":"a neutral test image","n":1,"size":"1024x1024","quality":"low"}`, source+"-hc"), string(dispatch.Body))
				response := fmt.Sprintf(`{"data":[{"b64_json":%q}],"usage":%s}`, png64, test.receipt)
				BeginZTAPIManagedImageAttempt(info)
				handoff, apiErr := ValidateZTAPIManagedImageResponse(info, &http.Response{StatusCode: 200, Header: http.Header{"X-Yunxin-Request-Id": {"req_synthetic_fixture"}}, Body: io.NopCloser(strings.NewReader(response))})
				require.Nil(t, apiErr)
				require.NotNil(t, handoff)
				used, err := relaycommon.NormalizeZTAPIImageUsageCandidate(info, handoff, []byte(response))
				if test.pending {
					require.ErrorIs(t, err, relaycommon.ErrZTAPIMediaUsagePending)
					require.True(t, used.Pending)
					require.Empty(t, used.GetDimensions())
					return
				}
				require.NoError(t, err)
				require.Equal(t, "2058", used.GetDimensions()["image_output"].String())
				require.Equal(t, "128", used.GetDimensions()["text_input"].String())
			})
		}
	}
}
