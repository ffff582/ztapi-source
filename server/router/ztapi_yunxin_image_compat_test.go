package router

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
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

func TestZTAPIYunxinImageClientCompatibility(t *testing.T) {
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_HOSTED_SEARCH_ENABLED", "0")
	translate := common.TranslateMessage
	require.NoError(t, i18n.Init())
	t.Cleanup(func() { common.TranslateMessage = translate })
	service.InitTokenEncoders()
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	const base = "https://ai.yunxinapi.com/hub"
	const canonical = "zt-gp-image-2"
	const spelling = "zt-gpt-image-2"
	const path = "/v1/images/generations"
	db, engine, user, _, regularKey := partialImageRouterFixture(t, "https://fixture.invalid")
	channel := model.Channel{Id: 2, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
		Name: "yunxin-image-compat-fixture", Key: "synthetic-not-a-provider-key", BaseURL: common.GetPointer(base),
		Models: "gpt-image-2,gpt-image-2.5-flare,gpt-image-2.5-sunburst", Group: "default"}
	require.NoError(t, db.Create(&channel).Error)
	for _, test := range []struct {
		id            int
		source, alias string
	}{{85, "gpt-image-2", canonical}, {119, "gpt-image-2.5-flare", "zt-gpt-image-2.5-flare"}, {120, "gpt-image-2.5-sunburst", "zt-gpt-image-2.5-sunburst"}} {
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: test.source, ChannelId: 2, Enabled: true}).Error)
		config := model.ZTAPIModelConfig{ID: test.id, SourceModel: test.source, PublicName: &test.alias, Protocol: model.ZTAPIProtocolOpenAICompatible,
			ProviderFamily: model.ZTAPIProviderOpenAI, EnabledGroups: `["default"]`, Version: 1, Published: true, PublicationSnapshotID: int64(2000 + test.id)}
		if test.id == 85 {
			require.NoError(t, db.Model(&config).UpdateColumn("publication_snapshot_id", config.PublicationSnapshotID).Error)
		} else {
			require.NoError(t, db.Create(&config).Error)
		}
		price, err := model.BuildZTAPIYunxinImagePriceSource20261211(test.source, config.ID, 7)
		require.NoError(t, err)
		price.Version = 2
		require.NoError(t, db.Create(&price).Error)
		_, protocol, err := types.BuildZTAPIYunxinImageProtocol20261211(test.source)
		require.NoError(t, err)
		snapshot := model.ZTAPIModelPublicationSnapshot{ID: config.PublicationSnapshotID, ModelConfigID: config.ID, ModelVersion: 1,
			SourceModel: test.source, PublicName: test.alias, Protocol: config.Protocol, ProviderFamily: config.ProviderFamily,
			EnabledGroups: config.EnabledGroups, AllowedChannelIDs: `[2]`, PriceSourceID: price.ID, ImageProtocolContractJSON: protocol,
			InputPricePerMillion: 3.9, OutputPricePerMillion: 23.4, CacheReadRatio: 1, CacheCreationRatio: 1, CacheCreation5mRatio: 1,
			CacheCreation1hRatio: 1, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1}
		require.NoError(t, db.Create(&snapshot).Error)
	}
	model.InvalidateZTAPIAliasCache()
	limitedKey := func(limit string, workbench bool) string {
		key, hash, prefix, err := common.GenerateZTAPIKey()
		require.NoError(t, err)
		now := common.GetTimestamp()
		token := model.Token{UserId: user.Id, KeyHash: hash, KeyPrefix: prefix, Status: common.TokenStatusEnabled,
			Name: "image-compat-model-limited", ExpiredTime: now + 1800, CreatedTime: now, RemainQuota: 500000,
			Group: "default", ModelLimitsEnabled: true, ModelLimits: limit}
		if workbench {
			token.Name, token.WorkbenchOnly = model.ZTAPIWorkbenchImageKeyPrefix+hash[:24], true
		}
		require.NoError(t, db.Create(&token).Error)
		return key
	}
	canonicalKey := limitedKey(canonical, false)
	otherKey := limitedKey("zt-gpt-image-2.5-flare", false)
	workbenchKey := limitedKey(canonical, true)

	var small bytes.Buffer
	require.NoError(t, png.Encode(&small, image.NewRGBA(image.Rect(0, 0, 4, 4))))
	client := service.GetHttpClient()
	previous := client.Transport
	t.Cleanup(func() { client.Transport = previous })
	hits := 0
	wantWire := ""
	wantPath, wantSize, wantQuality := path, "1024x1024", "low"
	client.Transport = ztapiImageOfflineTransport(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, base+wantPath, r.URL.String())
		imageIn := 0
		if wantPath == "/v1/images/edits" {
			require.NoError(t, r.ParseMultipartForm(1<<20))
			defer r.MultipartForm.RemoveAll()
			require.Len(t, r.MultipartForm.File["image"], 1)
			require.Equal(t, map[string][]string{"model": {wantWire}, "prompt": {"an empty cup"}, "size": {wantSize}, "quality": {wantQuality}, "n": {"1"}}, r.MultipartForm.Value)
			imageIn = 194
		} else {
			payload, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.JSONEq(t, fmt.Sprintf(`{"model":%q,"prompt":"an empty cup","size":%q,"quality":%q,"n":1}`, wantWire, wantSize, wantQuality), string(payload))
		}
		hits++
		body := fmt.Sprintf(`{"data":[{"b64_json":%q}],"usage":{"input_tokens":%d,"input_tokens_details":{"text_tokens":128,"image_tokens":%d},"output_tokens":2058,"output_tokens_details":{"image_tokens":2058,"text_tokens":0},"total_tokens":%d}}`, base64.StdEncoding.EncodeToString(small.Bytes()), 128+imageIn, imageIn, 2186+imageIn)
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {fmt.Sprintf("req_compat_fixture_%d", hits)}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	post := func(endpoint, key, input string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(input))
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	engine.POST("/api/token/", func(c *gin.Context) { c.Set("id", user.Id) }, controller.AddToken)
	issueSpelling := func() *httptest.ResponseRecorder {
		return post("/api/token/", regularKey, fmt.Sprintf(`{"name":"client image allowlist","status":1,"expired_time":-1,"remain_quota":500000,"model_limits_enabled":true,"model_limits":%q,"group":"default"}`, spelling))
	}
	issued := issueSpelling()
	var result struct {
		Success bool
		Data    struct {
			ID  int
			Key string
		}
	}
	require.NoError(t, common.Unmarshal(issued.Body.Bytes(), &result))
	require.True(t, result.Success, "ordinary Key issuance must accept the exact spelling while its publication is eligible")
	created, err := model.GetTokenByIds(result.Data.ID, user.Id)
	require.NoError(t, err)
	require.Equal(t, spelling, created.ModelLimits)
	spellingKey := result.Data.Key
	minimal := func(name, extra string) string {
		return fmt.Sprintf(`{"model":%q,"prompt":"an empty cup"%s}`, name, extra)
	}
	for _, test := range []struct {
		name, alias, key, extra, wire, billed string
	}{
		{"minimal canonical", canonical, regularKey, "", "gpt-image-2-hc", canonical},
		{"minimal spelling", spelling, regularKey, "", "gpt-image-2-hc", canonical},
		{"spelling key limit", spelling, spellingKey, "", "gpt-image-2-hc", canonical},
		{"canonical key limit", canonical, canonicalKey, "", "gpt-image-2-hc", canonical},
		{"sdk defaults", "zt-gpt-image-2.5-flare", regularKey, `,"size":"auto","quality":"auto","stream":false`, "gpt-image-2.5-flare-hc", "zt-gpt-image-2.5-flare"},
		{"DALL-E defaults", "zt-gpt-image-2.5-sunburst", regularKey, `,"quality":"standard","style":"vivid","user":"sdk-user","output_format":"png","background":"auto","moderation":"auto"`, "gpt-image-2.5-sunburst-hc", "zt-gpt-image-2.5-sunburst"},
		{"native options", canonical, regularKey, `,"size":"1024x1024","quality":"low","n":1,"response_format":"b64_json","style":"natural"`, "gpt-image-2-hc", canonical},
	} {
		t.Run(test.name, func(t *testing.T) {
			wantWire = test.wire
			before := hits
			resp := post(path, test.key, minimal(test.alias, test.extra))
			require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
			require.Equal(t, before+1, hits)
			var row model.ZTAPIRequestSettlement
			require.NoError(t, db.Order("id DESC").First(&row).Error)
			require.Equal(t, test.billed, row.PublicModel)
			require.Equal(t, model.ZTAPISettlementSettled, row.Status)
			require.EqualValues(t, 24328, row.ChargedQuota)
		})
	}
	for _, extra := range []string{`,"quality":"hd"`, `,"quality":"high"`, `,"quality":"medium"`, `,"size":"1536x1024"`,
		`,"response_format":"url"`, `,"n":2`, `,"n":0`, `,"n":null`, `,"n":"1"`, `,"stream":true`, `,"output_format":"jpeg"`,
		`,"output_format":"webp"`, `,"background":"transparent"`, `,"style":"animated"`, `,"user":null`, `,"moderation":true`,
		`,"size":null`, `,"quality":""`, `,"unknown":false`, `,"n":1,"n":2`, `,"model":"zt-gp-image-2"`} {
		t.Run("reject "+extra, func(t *testing.T) {
			before := hits
			var settlementsBefore, settlementsAfter int64
			require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Count(&settlementsBefore).Error)
			resp := post(path, regularKey, minimal(canonical, extra))
			require.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())
			require.Contains(t, resp.Body.String(), `"type":"invalid_request_error"`)
			require.Contains(t, resp.Body.String(), "n=1, size=1024x1024, quality=low, b64_json/png")
			require.Equal(t, before, hits)
			require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Count(&settlementsAfter).Error)
			require.Equal(t, settlementsBefore, settlementsAfter)
		})
	}
	before := hits
	require.Equal(t, http.StatusForbidden, post(path, otherKey, minimal(spelling, "")).Code)
	require.Equal(t, http.StatusForbidden, post(path, canonicalKey, minimal(spelling, "")).Code)
	require.Equal(t, http.StatusForbidden, post(path, workbenchKey, minimal(spelling, "")).Code)
	require.Equal(t, http.StatusBadRequest, post(path, workbenchKey, minimal(canonical, "")).Code)
	require.Equal(t, http.StatusNotFound, post("/v1/chat/completions", regularKey, minimal(spelling, "")).Code)
	require.Equal(t, http.StatusNotFound, post("/v1/openai/images/generations", regularKey, minimal(spelling, "")).Code)
	require.Equal(t, http.StatusBadRequest, post("/v1/v1/images/generations", regularKey, minimal(canonical, "")).Code)
	// The historical settlement snapshot must not acquire today's request policy.
	require.NoError(t, db.Model(&model.ZTAPIModelConfig{ID: 85}).UpdateColumn("publication_snapshot_id", 1632).Error)
	model.InvalidateZTAPIAliasCache()
	require.Equal(t, http.StatusBadRequest, post(path, regularKey, minimal(canonical, "")).Code)
	require.Equal(t, http.StatusNotFound, post(path, regularKey, minimal(spelling, "")).Code)
	require.Contains(t, issueSpelling().Body.String(), `"success":false`)
	require.Equal(t, before, hits)

	// Append a V3 snapshot exactly as a rollout does; the historical snapshot stays readable.
	var full model.ZTAPIModelPublicationSnapshot
	require.NoError(t, db.First(&full, 2085).Error)
	_, fullProtocol, err := types.BuildZTAPIYunxinImageFullTierProtocol20261211(full.SourceModel)
	require.NoError(t, err)
	full.ID, full.ModelVersion, full.ImageProtocolContractJSON = 3085, 2, fullProtocol
	require.NoError(t, db.Create(&full).Error)
	require.NoError(t, db.Model(&model.ZTAPIModelConfig{ID: 85}).Updates(map[string]any{"publication_snapshot_id": full.ID, "version": full.ModelVersion}).Error)
	model.InvalidateZTAPIAliasCache()
	wantWire = "gpt-image-2-hc"
	for _, tc := range []struct{ size, quality, targetSize, targetQuality string }{
		{"1024x1024", "low", "1024x1024", "low"}, {"1024x1536", "high", "1024x1536", "high"},
		{"1792x1024", "hd", "1536x1024", "high"}, {"1024x1792", "standard", "1024x1536", "medium"},
	} {
		wantSize, wantQuality = tc.targetSize, tc.targetQuality
		resp := post(path, spellingKey, minimal(spelling, fmt.Sprintf(`,"size":%q,"quality":%q`, tc.size, tc.quality)))
		require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	}

	edit := func(key, name, fileField string, options map[string]string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		require.NoError(t, form.WriteField("model", name))
		require.NoError(t, form.WriteField("prompt", "an empty cup"))
		for field, value := range options {
			require.NoError(t, form.WriteField(field, value))
		}
		file, fileErr := form.CreateFormFile(fileField, "fixture.png")
		require.NoError(t, fileErr)
		_, fileErr = file.Write(small.Bytes())
		require.NoError(t, fileErr)
		require.NoError(t, form.Close())
		req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	wantPath, wantSize, wantQuality = "/v1/images/edits", "1024x1536", "medium"
	for _, tc := range []struct {
		key, name, file string
		options         map[string]string
	}{
		{spellingKey, spelling, "image[]", map[string]string{"size": "1024x1792", "quality": "standard", "response_format": "b64_json", "user": "fixture"}},
		{workbenchKey, canonical, "image", map[string]string{"size": "1024x1536", "quality": "medium", "n": "1"}},
	} {
		resp := edit(tc.key, tc.name, tc.file, tc.options)
		require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
		var row model.ZTAPIRequestSettlement
		require.NoError(t, db.Order("id DESC").First(&row).Error)
		require.Equal(t, canonical, row.PublicModel)
		require.Equal(t, model.ZTAPISettlementSettled, row.Status)
		require.EqualValues(t, 24933, row.ChargedQuota)
	}
	after := hits
	require.Equal(t, http.StatusBadRequest, edit(spellingKey, spelling, "mask", nil).Code)
	require.Equal(t, http.StatusForbidden, edit(workbenchKey, spelling, "image", nil).Code)
	require.Equal(t, after, hits)
}
