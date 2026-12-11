package relay

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

const yunxinImageTestBase = "https://ai.yunxinapi.com/hub"

func yunxinFullTierMediaPriceFixture(t *testing.T, source string, configID int) string {
	t.Helper()
	price, err := model.BuildZTAPIYunxinImagePriceSource20261211(source, configID, 1)
	require.NoError(t, err)
	return price.MediaPriceContractJSON
}

func yunxinFullTierProtocolFixture(t *testing.T, source string) types.ZTAPIImageProtocolContract {
	t.Helper()
	protocol, raw, err := types.BuildZTAPIYunxinImageFullTierProtocol20261211(source)
	require.NoError(t, err)
	parsed, canonical, err := types.ParseZTAPIImageProtocolContract(raw)
	require.NoError(t, err)
	require.Equal(t, raw, canonical)
	require.Equal(t, protocol.EvidenceHash, parsed.EvidenceHash)
	return parsed
}

func yunxinImagePNGFixture(t *testing.T, width, height int) []byte {
	t.Helper()
	var body bytes.Buffer
	require.NoError(t, png.Encode(&body, image.NewGray(image.Rect(0, 0, width, height))))
	return body.Bytes()
}

func yunxinFullTierEditFixture(t *testing.T, source, public, size, quality string, reference []byte) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	fields := managedImageEditFields()
	fields["model"], fields["n"] = []string{public}, []string{"1"}
	fields["size"], fields["quality"] = []string{size}, []string{quality}
	delete(fields, "response_format")
	c, info, _ := managedImageEditFixture(t, []managedImageEditFile{{name: "client-filename.png", mime: "image/png", data: reference}}, fields)
	contract := yunxinFullTierProtocolFixture(t, source)
	info.OriginModelName, info.RelayMode = public, relayconstant.RelayModeImagesEdits
	info.ZTAPIPublicationSnapshot.PublicName, info.ZTAPIPublicationSnapshot.SourceModel = public, source
	info.ZTAPIPublicationSnapshot.PricePolicy = types.ZTAPIYunxinImagePolicy20261211
	info.ZTAPIPublicationSnapshot.ImageProtocolContract = &contract
	info.ChannelId, info.ChannelBaseUrl = 2, yunxinImageTestBase
	return c, info
}

func assertYunxinFullTierEditMultipart(t *testing.T, body []byte, contentType, physical, size, quality string, reference []byte) {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(contentType)
	require.NoError(t, err)
	require.Equal(t, "multipart/form-data", mediaType)
	require.NotEmpty(t, params["boundary"])
	form, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).ReadForm(1 << 20)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, form.RemoveAll()) })
	require.Equal(t, map[string][]string{
		"model": {physical}, "prompt": {"preserve these references"}, "n": {"1"}, "size": {size}, "quality": {quality},
	}, form.Value)
	require.Len(t, form.File, 1)
	require.Len(t, form.File["image"], 1)
	file := form.File["image"][0]
	require.Equal(t, "reference-1.png", file.Filename)
	require.Equal(t, "image/png", file.Header.Get("Content-Type"))
	reader, err := file.Open()
	require.NoError(t, err)
	defer reader.Close()
	var content bytes.Buffer
	_, err = content.ReadFrom(reader)
	require.NoError(t, err)
	require.Equal(t, reference, content.Bytes())
}

func TestZTAPIYunxinFullTierEditDispatchUsesVerifiedPhysicalModel(t *testing.T) {
	reference := yunxinImagePNGFixture(t, 256, 256)
	for _, tc := range []struct{ source, public, size, quality string }{
		{"gpt-image-2", "zt-gp-image-2", "1024x1024", "low"},
		{"gpt-image-2.5-flare", "zt-gpt-image-2.5-flare", "1536x1024", "medium"},
		{"gpt-image-2.5-sunburst", "zt-gpt-image-2.5-sunburst", "1024x1536", "high"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			c, info := yunxinFullTierEditFixture(t, tc.source, tc.public, tc.size, tc.quality, reference)
			originalContentType := c.Request.Header.Get("Content-Type")
			dispatch, apiErr := PrepareZTAPIManagedImageDispatch(c, info)
			require.Nil(t, apiErr)
			require.Equal(t, "/v1/images/edits", dispatch.ProviderPath)
			require.Equal(t, types.ZTAPIImageWireProtocolOpenAIImagesEdit, dispatch.WireProtocol)
			require.NotEqual(t, originalContentType, dispatch.ContentType)
			assertYunxinFullTierEditMultipart(t, dispatch.Body, dispatch.ContentType, tc.source+"-hc", tc.size, tc.quality, reference)
			require.Equal(t, tc.source+"-hc", info.UpstreamModelName)

			// A retry can reparse the admitted body even after dispatch rewrites
			// the outbound boundary; the same reference must survive byte for byte.
			require.NoError(t, c.Request.MultipartForm.RemoveAll())
			c.Request.MultipartForm, c.Request.PostForm = nil, nil
			c.Request.Header.Set("Content-Type", dispatch.ContentType)
			retry, apiErr := PrepareZTAPIManagedImageDispatch(c, info)
			require.Nil(t, apiErr)
			assertYunxinFullTierEditMultipart(t, retry.Body, retry.ContentType, tc.source+"-hc", tc.size, tc.quality, reference)
		})
	}
}

func TestZTAPIYunxinFullTierEditIsBoundToExactRoute(t *testing.T) {
	for _, tc := range []struct {
		channel, channelType int
		base                 string
	}{
		{7, constant.ChannelTypeOpenAI, yunxinImageTestBase},
		{2, constant.ChannelTypeOpenAI, "https://foreign.invalid/hub"},
		{2, constant.ChannelTypeAzure, yunxinImageTestBase},
	} {
		c, info := yunxinFullTierEditFixture(t, "gpt-image-2", "zt-gp-image-2", "1536x1024", "high", yunxinImagePNGFixture(t, 1, 1))
		info.ChannelId, info.ChannelType, info.ChannelBaseUrl = tc.channel, tc.channelType, tc.base
		dispatch, apiErr := PrepareZTAPIManagedImageDispatch(c, info)
		require.Nil(t, dispatch)
		require.NotNil(t, apiErr)
		require.Equal(t, 400, apiErr.StatusCode)
	}
}

func TestZTAPIYunxinFullTierEditRejectsInvalidInputBeforePrecharge(t *testing.T) {
	service.InitTokenEncoders()
	const source = "gpt-image-2"
	const public = "zt-gp-image-2"
	tokenHeavyPrompt := strings.Repeat(" a", 32001)
	require.Less(t, len(tokenHeavyPrompt), 128000)
	require.Greater(t, service.CountTextToken(tokenHeavyPrompt, source), 32000)
	for _, tc := range []struct {
		name, prompt, reason string
		reference            []byte
	}{
		{"prompt token limit", tokenHeavyPrompt, "prompt exceeds", yunxinImagePNGFixture(t, 1, 1)},
		{"prompt byte limit", strings.Repeat("a", 128001), "prompt exceeds", yunxinImagePNGFixture(t, 1, 1)},
		{"PNG signature only", "edit this", "PNG", []byte("\x89PNG\r\n\x1a\n")},
		{"PNG dimension limit", "edit this", "PNG", yunxinImagePNGFixture(t, 4097, 1)},
		{"reference byte limit", "edit this", "size limits", make([]byte, (20<<20)+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fields := managedImageEditFields()
			fields["model"], fields["n"], fields["size"], fields["quality"] = []string{public}, []string{"1"}, []string{"1024x1024"}, []string{"low"}
			fields["prompt"] = []string{tc.prompt}
			delete(fields, "response_format")
			c, info, _ := managedImageEditFixture(t, []managedImageEditFile{{name: "reference.png", mime: "image/png", data: tc.reference}}, fields)
			protocol := yunxinFullTierProtocolFixture(t, source)
			info.OriginModelName, info.RelayMode = public, relayconstant.RelayModeImagesEdits
			info.ZTAPIPublicationSnapshot.PublicName, info.ZTAPIPublicationSnapshot.SourceModel = public, source
			info.ZTAPIPublicationSnapshot.PricePolicy = types.ZTAPIYunxinImagePolicy20261211
			info.ZTAPIPublicationSnapshot.ImageProtocolContract = &protocol
			precharge := false
			apiErr := WithZTAPIImageAdmission(c, info, func() *types.NewAPIError { precharge = true; return nil })
			require.NotNil(t, apiErr)
			require.Contains(t, apiErr.Error(), tc.reason)
			require.False(t, precharge)
		})
	}
}

func TestZTAPIYunxinFullTierEditUsesUncachedImageInputReceipt(t *testing.T) {
	const source = "gpt-image-2"
	const usage = `{"input_tokens":217,"input_tokens_details":{"text_tokens":23,"image_tokens":194},"output_tokens":2058,"output_tokens_details":{"image_tokens":2058,"text_tokens":0},"total_tokens":2275}`
	png64 := base64.StdEncoding.EncodeToString(yunxinImagePNGFixture(t, 1536, 1024))
	for _, tc := range []struct {
		name, receipt string
		pending       bool
	}{
		{"legal edit", usage, false},
		{"missing usage", "null", true},
		{"wrong aggregate", strings.Replace(usage, `"total_tokens":2275`, `"total_tokens":2274`, 1), true},
		{"negative image input", strings.Replace(usage, `"image_tokens":194`, `"image_tokens":-194`, 1), true},
		{"unverified cache field", strings.Replace(usage, `"image_tokens":194`, `"image_tokens":194,"cached_tokens":0`, 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := yunxinFullTierEditFixture(t, source, "zt-gp-image-2", "1024x1536", "medium", yunxinImagePNGFixture(t, 1, 1))
			info.ZTAPIPublicationSnapshot.MediaPriceContractJSON = yunxinFullTierMediaPriceFixture(t, source, 85)
			_, dispatchErr := PrepareZTAPIManagedImageDispatch(c, info)
			require.Nil(t, dispatchErr)
			response := fmt.Sprintf(`{"data":[{"b64_json":%q}],"usage":%s}`, png64, tc.receipt)
			BeginZTAPIManagedImageAttempt(info)
			handoff, apiErr := ValidateZTAPIManagedImageResponse(info, &http.Response{
				StatusCode: 200, Header: http.Header{"X-Yunxin-Request-Id": {"req_yunxin_edit_fixture"}}, Body: io.NopCloser(strings.NewReader(response)),
			})
			require.Nil(t, apiErr, "a valid landscape PNG is allowed for a portrait request")
			evidence, err := relaycommon.NormalizeZTAPIImageUsageCandidate(info, handoff, []byte(response))
			if tc.pending {
				require.ErrorIs(t, err, relaycommon.ErrZTAPIMediaUsagePending)
				require.Empty(t, evidence.GetDimensions())
				return
			}
			require.NoError(t, err)
			require.Equal(t, "194", evidence.GetDimensions()["image_input"].String())
			require.Equal(t, "image_input", evidence.GetPriceRuleIDs()["image_input"])
			for _, unbind := range []func(*relaycommon.RelayInfo){
				func(copy *relaycommon.RelayInfo) { copy.ZTAPIPublicationSnapshot.PricePolicy = "other-policy" },
				func(copy *relaycommon.RelayInfo) { copy.ChannelId = 7 },
				func(copy *relaycommon.RelayInfo) { copy.ChannelType = constant.ChannelTypeAzure },
				func(copy *relaycommon.RelayInfo) { copy.UpstreamModelName = source },
			} {
				channel := *info.ChannelMeta
				unbound := &relaycommon.RelayInfo{RelayMode: info.RelayMode, RequestURLPath: info.RequestURLPath,
					ZTAPIPublicationSnapshot: info.ZTAPIPublicationSnapshot.Clone(), ChannelMeta: &channel}
				unbind(unbound)
				_, err := relaycommon.NormalizeZTAPIImageUsageCandidate(unbound, handoff, []byte(response))
				require.ErrorContains(t, err, "image edit pricing is not published")
			}
		})
	}
}

func TestZTAPIYunxinFullTierNativeUsageSettlesExactly(t *testing.T) {
	service.InitTokenEncoders()
	const initialQuota = 500000
	const requestID = "req_yunxin_fulltier_fixture"
	reference := yunxinImagePNGFixture(t, 256, 256)
	for _, tc := range []struct {
		name, source, public, size, quality, points string
		configID, width, height                     int
		text, imageIn, imageOut, chargedQuota       int64
		edit                                        bool
	}{
		{"image 2 edit", "gpt-image-2", "zt-gp-image-2", "1024x1024", "low", "17.01336624", 85, 1254, 1254, 23, 194, 2058, 24729, true},
		{"flare edit", "gpt-image-2.5-flare", "zt-gpt-image-2.5-flare", "1024x1024", "low", "4.74738576", 119, 1254, 1254, 39, 256, 515, 6900, true},
		{"sunburst edit", "gpt-image-2.5-sunburst", "zt-gpt-image-2.5-sunburst", "1024x1024", "low", "17.01336624", 120, 1254, 1254, 23, 194, 2058, 24729, true},
		{"portrait selector landscape output", "gpt-image-2.5-sunburst", "zt-gpt-image-2.5-sunburst", "1024x1536", "low", "2.81736000", 120, 1536, 1024, 42, 0, 343, 4095, false},
		{"landscape generation", "gpt-image-2", "zt-gp-image-2", "1536x1024", "medium", "11.09234880", 85, 1536, 1024, 36, 0, 1372, 16123, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/v1/images/generations"
			var c *gin.Context
			var info *relaycommon.RelayInfo
			if tc.edit {
				path = "/v1/images/edits"
				c, info = yunxinFullTierEditFixture(t, tc.source, tc.public, tc.size, tc.quality, reference)
			} else {
				body := validManagedImageBody()
				body["model"], body["size"], body["quality"], body["response_format"] = tc.public, tc.size, tc.quality, "b64_json"
				c, info = managedImageFixture(t, http.MethodPost, path, body)
				info.OriginModelName, info.RelayMode = tc.public, relayconstant.RelayModeImagesGenerations
				info.ZTAPIPublicationSnapshot.PublicName, info.ZTAPIPublicationSnapshot.SourceModel = tc.public, tc.source
				info.ZTAPIPublicationSnapshot.PricePolicy = types.ZTAPIYunxinImagePolicy20261211
				protocol := yunxinFullTierProtocolFixture(t, tc.source)
				info.ZTAPIPublicationSnapshot.ImageProtocolContract = &protocol
				t.Cleanup(func() { common.CleanupBodyStorage(c) })
			}
			info.ZTAPIPublicationSnapshot.MediaPriceContractJSON = yunxinFullTierMediaPriceFixture(t, tc.source, tc.configID)
			db := setupZTAPIImageBillingChain(t, c, info, initialQuota, -1)
			require.NoError(t, db.Create(&model.Channel{Id: 2, Name: "yunxin-fixture", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI}).Error)
			common.SetContextKey(c, constant.ContextKeyChannelId, 2)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, yunxinImageTestBase)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.public)
			require.Nil(t, WithZTAPIImageAdmission(c, info, func() *types.NewAPIError {
				return service.PreConsumeBilling(c, 0, info)
			}))
			reserved := int64(info.Billing.GetPreConsumedQuota())
			require.Greater(t, reserved, tc.chargedQuota)

			png64 := base64.StdEncoding.EncodeToString(yunxinImagePNGFixture(t, tc.width, tc.height))
			usage := fmt.Sprintf(`{"input_tokens":%d,"input_tokens_details":{"text_tokens":%d,"image_tokens":%d},"output_tokens":%d,"output_tokens_details":{"image_tokens":%d,"text_tokens":0},"total_tokens":%d}`,
				tc.text+tc.imageIn, tc.text, tc.imageIn, tc.imageOut, tc.imageOut, tc.text+tc.imageIn+tc.imageOut)
			response := fmt.Sprintf(`{"data":[{"b64_json":%q}],"usage":%s}`, png64, usage)
			service.InitHttpClient()
			client := service.GetHttpClient()
			oldTransport := client.Transport
			t.Cleanup(func() { client.Transport = oldTransport })
			calls := 0
			client.Transport = gptImageTestTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, yunxinImageTestBase+path, request.URL.String())
				body, err := io.ReadAll(request.Body)
				require.NoError(t, err)
				if tc.edit {
					assertYunxinFullTierEditMultipart(t, body, request.Header.Get("Content-Type"), tc.source+"-hc", tc.size, tc.quality, reference)
				} else {
					require.JSONEq(t, fmt.Sprintf(`{"model":%q,"prompt":"a neutral test image","n":1,"size":%q,"quality":%q}`, tc.source+"-hc", tc.size, tc.quality), string(body))
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}, "X-Yunxin-Request-Id": {requestID}}, Body: io.NopCloser(strings.NewReader(response))}, nil
			})
			require.Nil(t, ImageHelper(c, info))
			require.Equal(t, 1, calls)
			require.Equal(t, response, c.MustGet("ztapi_image_test_recorder").(*httptest.ResponseRecorder).Body.String())
			var row model.ZTAPIRequestSettlement
			require.NoError(t, db.Where("request_id = ?", info.RequestId).Take(&row).Error)
			require.Equal(t, model.ZTAPISettlementSettled, row.Status)
			require.Equal(t, tc.chargedQuota, row.ChargedQuota)
			var adjustment model.BalanceLedger
			require.NoError(t, db.Where("request_id = ? AND source_type = ?", info.RequestId, model.BalanceLedgerSourceUsageSettlement).Take(&adjustment).Error)
			require.Equal(t, reserved-tc.chargedQuota, adjustment.Delta)
			var user model.User
			require.NoError(t, db.First(&user, info.UserId).Error)
			require.EqualValues(t, initialQuota-tc.chargedQuota, user.Quota)
			var log model.Log
			require.NoError(t, db.Where("request_id = ? AND type = ?", info.RequestId, model.LogTypeConsume).Take(&log).Error)
			require.EqualValues(t, tc.chargedQuota, log.Quota)
			require.Equal(t, requestID, log.UpstreamRequestId)
			evidence := info.GetZTAPIMediaUsageEvidence()
			require.NotNil(t, evidence)
			require.False(t, evidence.Pending)
			dimensions := evidence.GetDimensions()
			require.Equal(t, map[string]decimal.Decimal{"text_input": decimal.NewFromInt(tc.text), "image_input": decimal.NewFromInt(tc.imageIn), "image_output": decimal.NewFromInt(tc.imageOut)}, dimensions)
			points := dimensions["text_input"].Mul(decimal.NewFromInt(5)).Add(dimensions["image_input"].Mul(decimal.NewFromInt(8))).
				Add(dimensions["image_output"].Mul(decimal.NewFromInt(30))).Mul(decimal.RequireFromString("0.40")).Mul(decimal.RequireFromString("6.708")).Shift(-4)
			require.Equal(t, tc.points, points.StringFixed(8))
		})
	}
}
