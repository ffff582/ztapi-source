package router

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type ztapiImageOfflineTransport func(*http.Request) (*http.Response, error)

func (transport ztapiImageOfflineTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestZTAPIYunxinImageWorkbenchAndRegularKeySettleSameLedger(t *testing.T) {
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	translate := common.TranslateMessage
	require.NoError(t, i18n.Init())
	t.Cleanup(func() { common.TranslateMessage = translate })
	t.Setenv("ZTAPI_HOSTED_SEARCH_ENABLED", "0")
	service.InitTokenEncoders()
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	const base = "https://ai.yunxinapi.com/hub"
	const source = "gpt-image-2.5-flare"
	const alias = "zt-gpt-image-2.5-flare"
	db, engine, user, regularToken, regularKey := partialImageRouterFixture(t, "https://fixture.invalid")
	channel := model.Channel{Id: 2, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "yunxin-image-fixture", Key: "synthetic-not-a-provider-key", BaseURL: common.GetPointer(base), Models: source, Group: "default"}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: source, ChannelId: 2, Enabled: true}).Error)
	name := alias
	config := model.ZTAPIModelConfig{ID: 119, SourceModel: source, PublicName: &name, Protocol: model.ZTAPIProtocolOpenAICompatible, ProviderFamily: model.ZTAPIProviderOpenAI, EnabledGroups: `["default"]`, Version: 1, Published: true, PublicationSnapshotID: 1633}
	require.NoError(t, db.Create(&config).Error)
	price, err := model.BuildZTAPIYunxinImagePriceSource20261211(source, config.ID, 7)
	require.NoError(t, err)
	price.Version = 1
	require.NoError(t, db.Create(&price).Error)
	_, protocol, err := types.BuildZTAPIYunxinImageProtocol20261211(source)
	require.NoError(t, err)
	snapshot := model.ZTAPIModelPublicationSnapshot{ID: 1633, ModelConfigID: config.ID, ModelVersion: 1, SourceModel: source, PublicName: alias, Protocol: config.Protocol, ProviderFamily: config.ProviderFamily,
		EnabledGroups: config.EnabledGroups, AllowedChannelIDs: `[2]`, PriceSourceID: price.ID, ImageProtocolContractJSON: protocol, InputPricePerMillion: 3.9, OutputPricePerMillion: 23.4,
		CacheReadRatio: 1, CacheCreationRatio: 1, CacheCreation5mRatio: 1, CacheCreation1hRatio: 1, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1}
	require.NoError(t, db.Create(&snapshot).Error)
	model.InvalidateZTAPIAliasCache()

	// Exercise issuance and real TokenAuth/distribution/settlement while replacing
	// only authenticated account identity and supplier HTTP transport.
	engine.POST("/api/workbench/keys", controller.ZTAPIWorkbenchNativeImageScope, func(c *gin.Context) { c.Set("id", user.Id) }, controller.CreateZTAPIWorkbenchImageKey)
	engine.GET("/api/workbench/models", controller.ZTAPIWorkbenchNativeImageScope, func(c *gin.Context) { c.Set("id", user.Id) }, controller.GetZTAPIWorkbenchImageModels)
	get := httptest.NewRequest(http.MethodGet, "/api/workbench/models", nil)
	get.Header.Set("X-ZTAPI-Workbench-Scope", "native-image-v1")
	directory := httptest.NewRecorder()
	engine.ServeHTTP(directory, get)
	require.Equal(t, 200, directory.Code)
	require.Contains(t, directory.Body.String(), `"image_capabilities":`)
	require.Contains(t, directory.Body.String(), `"supports_edits":false`)
	require.NotContains(t, directory.Body.String(), `"output_compression"`)
	require.NotContains(t, directory.Body.String(), "yunxinapi.com")
	issue := httptest.NewRequest(http.MethodPost, "/api/workbench/keys", strings.NewReader(fmt.Sprintf(`{"status":1,"expired_time":%d,"remain_quota":500000,"model_limits_enabled":true,"model_limits":%q}`, common.GetTimestamp()+1800, alias)))
	issue.Header.Set("X-ZTAPI-Workbench-Scope", "native-image-v1")
	created := httptest.NewRecorder()
	engine.ServeHTTP(created, issue)
	require.Equal(t, 200, created.Code)
	var key struct {
		Data struct {
			ID  int
			Key string
		}
	}
	require.NoError(t, common.Unmarshal(created.Body.Bytes(), &key))
	require.Positive(t, key.Data.ID)
	require.True(t, common.IsValidZTAPIKey(key.Data.Key))
	require.Equal(t, "no-store", created.Header().Get("Cache-Control"))
	var small bytes.Buffer
	require.NoError(t, png.Encode(&small, image.NewRGBA(image.Rect(0, 0, 4, 4))))
	client := service.GetHttpClient()
	previous := client.Transport
	t.Cleanup(func() { client.Transport = previous })
	hits := 0
	client.Transport = ztapiImageOfflineTransport(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, base+"/v1/images/generations", r.URL.String())
		payload, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.JSONEq(t, `{"model":"gpt-image-2.5-flare-hc","prompt":"an empty cup","size":"1024x1024","quality":"low","n":1}`, string(payload))
		hits++
		body := fmt.Sprintf(`{"data":[{"b64_json":%q}],"usage":{"input_tokens":128,"input_tokens_details":{"text_tokens":128,"image_tokens":0},"output_tokens":2058,"output_tokens_details":{"image_tokens":2058,"text_tokens":0},"total_tokens":2186}}`, base64.StdEncoding.EncodeToString(small.Bytes()))
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {fmt.Sprintf("req_fixture_image_%d", hits)}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for _, token := range []struct {
		id  int
		key string
	}{{regularToken.Id, regularKey}, {key.Data.ID, key.Data.Key}} {
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"zt-gpt-image-2.5-flare","prompt":"an empty cup","size":"1024x1024","quality":"low","n":1,"response_format":"b64_json"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token.key)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, 200, rec.Code)
		var done model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("user_id = ? AND token_id = ?", user.Id, token.id).First(&done).Error)
		require.Equal(t, model.ZTAPISettlementSettled, done.Status)
		require.EqualValues(t, 24328, done.ChargedQuota)
	}
	require.Equal(t, 2, hits)
}
