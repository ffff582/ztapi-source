package router

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const rc39FixturePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAAAXNSR0IArs4c6QAAAARnQU1BAACxjwv8YQUAAAAJcEhZcwAADsMAAA7DAcdvqGQAAAANSURBVBhXY2D4z/AfAAQBAf9eLuGlAAAAAElFTkSuQmCC"
const rc39HDQuestion = "What color is the right half of the image? Reply with one English word."

// Body hashes from the offline HD driver lock. No supplier credentials or pricing data.
var rc39HDWireHashes = map[string]string{
	"zt-claude-opus-5.5":   "0d914068d11f7925890038248d5b7666b7edc55c58d4db367effc5bf3e016846",
	"zt-claude-fable-5":    "fa15fa0b86e20577c1cd9c268391f74090ccaa59d965d87e52d5677bcc64cfe2",
	"zt-claude-fable-5-1":  "1b7bc7655dda9437a247fdf8dc18819425a0b4f38705945d930a97c19a0b2434",
	"zt-claude-fable-5-2":  "1503ab3e5b0b42772031ed6c0c7f23aeb1ca7ff66a25f275aec6d19919ba3c86",
	"zt-claude-haiku-4.5":  "c2b0a3e50d9a753f223afb9d00b831a87a59763fa335775870a731f9240a87c3",
	"zt-claude-haiku-5.5":  "67e50ce0db287df5c114c5b5040f339e8303744e7f3e7010142290b758b4e710",
	"zt-claude-opus-4.6":   "745995e8bd04f63c6d08c2298da4d3aa6afe5c9cb8e8a3637e522da0e2b6b825",
	"zt-claude-opus-4.7":   "421ff27b58dfb885e85142e748871b5e7836bfc48f000180e8fd544cdb0f8968",
	"zt-claude-opus-4.8":   "b73a86af759301a3436405aacc0d8038efdca5ccb373c9ba13921d91cf550567",
	"zt-claude-opus-5":     "f4f96d7a3603c0f5a16a00f109802238e3e283101b2d1e3b14b04db7ce9052e5",
	"zt-claude-sonnet-4.6": "6f284f848f53aebfce18dc344aa1a6315fd3d9864d84f00b94ae5681dcbd97f5",
	"zt-claude-sonnet-5":   "4818d4402d4f217559e79a176f5f32606c0a203a3773e0d7160cbe10398aaf1a",
	"zt-claude-sonnet-5.5": "73f4c50c95fb6fc95465c8898a68af6aad9539422ee2c60cd9a34a1e07c90e86",
	"zt-gpt-6.1-terra":     "2273742287a6338b95fc1b18cca305414958a3630fe01b98119cc21f1faf8fca",
	"zt-gpt-6.2-astra":     "264c9db4bee7e74b802a37243fe6c708e004f746557947f4828f9b02c24e73f4",
	"zt-gpt-6.2-sol":       "2b047a9dfd6051b46e7c2551d8316d76ed6af7eceadde835f79916d5b3c95a8a",
	"zt-kimi-k2.5":         "3178a638addba574b38fae9b950bac6e043511acc161e8583c7805f006d9d3aa",
}

func rc39HDWire(t *testing.T, public, protocol, encoded string) string {
	t.Helper()
	image, text := map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + encoded, "detail": "high"},
		map[string]any{"type": "input_text", "text": rc39HDQuestion}
	if public == "zt-kimi-k2.5" {
		image["detail"] = "auto"
	}
	wire := map[string]any{"model": public, "stream": true}
	if protocol == "messages" {
		image = map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": encoded}}
		text["type"] = "text"
		wire["messages"] = []any{map[string]any{"role": "user", "content": []any{text, image}}}
		wire["max_tokens"] = 1024
	} else {
		wire["input"] = []any{map[string]any{"role": "user", "content": []any{text, image}}}
		wire["max_output_tokens"], wire["store"] = 1024, false
	}
	raw, err := json.Marshal(wire)
	require.NoError(t, err)
	require.Equal(t, rc39HDWireHashes[public], common.HashZTAPIKey(string(raw)), public)
	return string(raw)
}

type rc39TestTransport func(*http.Request) (*http.Response, error)

func (f rc39TestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWorkbenchRC39VisionMeteringE2E(t *testing.T) {
	testWorkbenchRC39VisionMeteringE2E(t, 1, 500_000_000, 250_000, rc39FixturePNG, false)
}

func TestWorkbenchRC39VisionHDMeteringE2E(t *testing.T) {
	testWorkbenchRC39VisionMeteringE2E(t, 2, 4_000_000_000, 2_000_000, rc39HDEncodedFixture(t), false)
}

func TestWorkbenchRC40VisionV3MountedKeyLifecycleE2E(t *testing.T) {
	testWorkbenchRC39VisionMeteringE2E(t, 3, 4_000_000_000, 2_000_000, rc39HDEncodedFixture(t), false)
}

func TestWorkbenchRC40VisionV4SupplementMountedTwoRoutes(t *testing.T) {
	testWorkbenchRC39VisionMeteringE2E(t, 4, 250_000_000, 125_000, rc39HDEncodedFixture(t), false)
}

func TestWorkbenchRC40VisionV4SupplementMountedReleasedHoldNoReplay(t *testing.T) {
	testWorkbenchRC39VisionMeteringE2E(t, 4, 250_000_000, 125_000, rc39HDEncodedFixture(t), true)
}

func rc39HDEncodedFixture(t *testing.T) string {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join("testdata", "rc39-vision-hd", "fixture-2048x2048.png"))
	require.NoError(t, err)
	require.Len(t, fixture, 18516)
	require.Equal(t, "7b2d9bc66a820c6d1fea60a707502e974370d9d9aa2261cb5b26182973f9ef02", common.HashZTAPIKey(string(fixture)))
	config, err := png.DecodeConfig(bytes.NewReader(fixture))
	require.NoError(t, err)
	require.Equal(t, 2048, config.Width)
	require.Equal(t, 2048, config.Height)
	return base64.StdEncoding.EncodeToString(fixture)
}

func testWorkbenchRC39VisionMeteringE2E(t *testing.T, version int, nanoU int64, taskLimit int, fixturePNG string, releaseUnsent bool) {
	t.Helper()
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	translate := common.TranslateMessage
	require.NoError(t, i18n.Init())
	t.Cleanup(func() { common.TranslateMessage = translate })
	initializeRouterRelayTestColumnNames(t)
	dsn := filepath.Join(t.TempDir(), "rc39.db")
	db := setupZTAPIAuthRouterTestDBWithDSN(t, dsn)
	oldRate, oldBatch, oldQuota := setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit
	setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = false, false, 500000
	t.Cleanup(func() {
		setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = oldRate, oldBatch, oldQuota
		model.InvalidateZTAPIAliasCache()
	})
	ratio_setting.InitRatioSettings()
	service.InitTokenEncoders()
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.BalanceLedger{}, &model.BillingRefundPending{},
		&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementFinalizationIntent{}, &model.ZTAPIWorkbenchTask{},
		&model.ZTAPIWorkbenchPilotSpend{}, &model.ZTAPIModelConfig{}, &model.ZTAPIModelPriceSource{}, &model.ZTAPIModelPublicationSnapshot{}, &model.ZTAPIHealthState{}))
	require.NoError(t, model.MigrateZTAPISupplierRefund(db))
	require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
	require.NoError(t, model.MigrateZTAPISettlementLogOutbox(db))
	require.NoError(t, model.MigrateLogDBZTAPISettlementLogs(db))
	require.NoError(t, model.MigrateZTAPIFinanceAlerts(db))
	require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))

	user := model.User{Username: "rc39-vision", AffCode: "rc39-vision", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", Quota: 3 * taskLimit}
	if version >= 3 {
		user.Username, user.Quota = "rc40v9cb86cefdd", taskLimit
		if version == 4 {
			user.Username = "rc40vdf4facd81c"
		}
		oldCritical := common.CriticalRateLimitEnable
		common.CriticalRateLimitEnable = false
		t.Cleanup(func() { common.CriticalRateLimitEnable = oldCritical })
	}
	require.NoError(t, db.Create(&user).Error)
	peer := user
	peer.Id, peer.Username, peer.AffCode = 0, "rc39-other", "rc39-other"
	require.NoError(t, db.Create(&peer).Error)
	seedKey := func(uid int, public string) string {
		secret, hash, prefix, err := common.GenerateZTAPIWorkbenchKey()
		require.NoError(t, err)
		key := model.Token{UserId: uid, KeyHash: hash, KeyPrefix: prefix, Status: common.TokenStatusEnabled, RemainQuota: taskLimit,
			ExpiredTime: time.Now().Add(10 * time.Minute).Unix(), ModelLimitsEnabled: true, ModelLimits: public, WorkbenchOnly: true}
		require.NoError(t, db.Create(&key).Error)
		return secret
	}
	const yunxin = "https://ai.yunxinapi.com/hub"
	const xcloud = "https://www.xcloudtoken.com"
	type vector struct {
		public, source, upstream, origin, client, path string
		channel                                        int
	}
	vectors := []vector{
		{"zt-claude-fable-5", "claude-fable-5", "claude-fable-5-hc", yunxin, "messages", "/v1/chat/completions", 2},
		{"zt-claude-haiku-4.5", "claude-haiku-4-5-20251001", "claude-haiku-4-5-20251001-hc", yunxin, "messages", "/v1/chat/completions", 2},
		{"zt-claude-opus-4.6", "claude-opus-4-6", "claude-opus-4-6-hc", yunxin, "messages", "/v1/chat/completions", 2},
		{"zt-claude-opus-4.7", "claude-opus-4-7", "claude-opus-4-7-hc", yunxin, "messages", "/v1/chat/completions", 2},
		{"zt-claude-opus-4.8", "claude-opus-4-8", "claude-opus-4-8-hc", yunxin, "messages", "/v1/chat/completions", 2},
		{"zt-claude-opus-5", "claude-opus-5", "claude-opus-5-hc", yunxin, "messages", "/v1/chat/completions", 2},
		{"zt-claude-opus-5.5", "claude-opus-5-5", "claude-opus-5-5-hc", yunxin, "messages", "/v1/chat/completions", 2},
		{"zt-claude-sonnet-4.6", "claude-sonnet-4-6", "claude-sonnet-4-6-hc", yunxin, "messages", "/v1/chat/completions", 2},
		{"zt-claude-sonnet-5", "claude-sonnet-5", "claude-sonnet-5-hc", yunxin, "messages", "/v1/chat/completions", 2},
		{"zt-claude-fable-5-1", "claude-fable-5-1", "claude-fable-5-1", xcloud, "messages", "/v1/chat/completions", 4},
		{"zt-claude-fable-5-2", "claude-fable-5-2", "claude-fable-5-2", xcloud, "messages", "/v1/messages", 4},
		{"zt-claude-haiku-5.5", "claude-haiku-5-5", "claude-haiku-5-5", xcloud, "messages", "/v1/messages", 4},
		{"zt-claude-sonnet-5.5", "claude-sonnet-5-5", "claude-sonnet-5-5", xcloud, "messages", "/v1/messages", 4},
		{"zt-gpt-6.1-terra", "gpt-6.1-terra", "gpt-6.1-terra", xcloud, "responses", "/v1/responses", 7},
		{"zt-gpt-6.2-astra", "gpt-6.2-astra", "gpt-6.2-astra", xcloud, "responses", "/v1/responses", 7},
		{"zt-gpt-6.2-sol", "gpt-6.2-sol", "gpt-6.2-sol", xcloud, "responses", "/v1/responses", 7},
		{"zt-kimi-k2.5", "kimi-k2.5", "kimi-k2.5", yunxin, "responses", "/v1/chat/completions", 2},
	}
	if version == 4 {
		vectors = []vector{vectors[12], vectors[16]}
	}
	expires := time.Now().Add(10 * time.Minute).Unix()
	capJSON := map[string]any{"version": version, "qa_group": "default", "expires_at": expires, "budget_nano_u": nanoU, "max_requests": len(vectors)}
	config := map[string]any{"opus_beta": true, "joint_execution": true, "dispatch_enabled": true,
		"task_limit_quota": taskLimit, "user_ids": []int{user.Id}, "rc39_vision_metering": capJSON}
	var pins []WorkbenchAcceptanceModel
	wires, keys := map[string]string{}, map[string]string{}
	byUpstream := map[string]vector{}
	question, imageTokenBound := "Name the color", 128
	if version >= 2 {
		question, imageTokenBound = rc39HDQuestion, 8192
	}
	credential := func(ch int) string { return fmt.Sprintf("synthetic-rc39-channel-%d", ch) }
	for _, ch := range []int{2, 4, 7} {
		origin := xcloud
		if ch == 2 {
			origin = yunxin
		}
		var sources []string
		mapping := map[string]string{}
		for _, v := range vectors {
			if v.channel == ch {
				sources = append(sources, v.source)
				mapping[v.source] = v.upstream
			}
		}
		raw, err := json.Marshal(mapping)
		require.NoError(t, err)
		mapped := string(raw)
		require.NoError(t, db.Create(&model.Channel{Id: ch, Name: credential(ch), Type: constant.ChannelTypeOpenAI,
			Status: common.ChannelStatusEnabled, Key: credential(ch), BaseURL: &origin, Models: strings.Join(sources, ","), Group: "default", ModelMapping: &mapped}).Error)
	}
	for _, v := range vectors {
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: v.source, ChannelId: v.channel, Enabled: true, Weight: 1}).Error)
		seedWorkbenchRouterPublicTariff(t, db, v.channel, v.source, v.public, v.public == "zt-claude-sonnet-5.5")
		pub, err := model.GetZTAPIRuntimePublication(v.public)
		require.NoError(t, err, "publication %s", v.public)
		wire := fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":[{"type":"input_text","text":"Name the color"},{"type":"input_image","image_url":%q,"detail":"low"}]}],"max_output_tokens":1024,"stream":true,"store":false}`, v.public, "data:image/png;base64,"+fixturePNG)
		if v.client == "messages" {
			wire = fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":[{"type":"text","text":"Name the color"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":%q}}]}],"stream":true,"max_tokens":1024}`, v.public, fixturePNG)
		}
		if version >= 2 {
			wire = rc39HDWire(t, v.public, v.client, fixturePNG)
		}
		pins = append(pins, WorkbenchAcceptanceModel{Model: v.public, Version: pub.Version, SnapshotID: pub.SnapshotID,
			ChannelID: v.channel, UpstreamOrigin: v.origin, CredentialSHA256: common.HashZTAPIKey(credential(v.channel)),
			Execution: &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: v.client, UpstreamProtocol: strings.TrimPrefix(v.path, "/v1/"),
				SourceModel: v.source, UpstreamModel: v.upstream, PriceSourceID: pub.PriceSourceID, PriceSourceVersion: pub.PriceSourceVersion,
				ReceiptSHA256: common.HashZTAPIKey("fixture-text-" + v.public), ImageInputs: model.ZTAPIWorkbenchInlineImageInputs,
				MaxInputTokensPerImage: imageTokenBound, ImageProbeBodySHA256: common.HashZTAPIKey(wire)}})
		if v.path == "/v1/chat/completions" {
			pins[len(pins)-1].Execution.UpstreamProtocol = "chat-completions"
		}
		wires[v.public], byUpstream[v.upstream] = wire, v
		if version < 3 {
			keys[v.public] = seedKey(user.Id, v.public)
		}
	}
	config["models"] = pins
	path := filepath.Join(t.TempDir(), "rc39.json")
	writeConfig := func() {
		t.Helper()
		raw, err := json.Marshal(config)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0600))
	}
	mount := func() *gin.Engine {
		t.Helper()
		engine := gin.New()
		engine.Use(middleware.RequestId(), middleware.I18n())
		require.NoError(t, MountZTAPIWorkbenchRC39VisionMetering(engine, path, user.Id))
		return engine
	}
	writeConfig()
	require.Error(t, MountZTAPIWorkbenchOpusBeta(gin.New(), path))
	require.Error(t, mountWorkbenchPilotFile(gin.New(), path))
	require.Error(t, MountZTAPIWorkbenchRC39VisionMetering(gin.New(), path, peer.Id))
	for _, bound := range []struct {
		field string
		wrong any
	}{
		{"budget_nano_u", nanoU + 1}, {"max_requests", 18}, {"version", 99},
		{"expires_at", time.Now().Add(31 * time.Minute).Unix()}, {"expires_at", time.Now().Unix() - 1}, {"qa_group", "auto"},
	} {
		original := capJSON[bound.field]
		capJSON[bound.field] = bound.wrong
		writeConfig()
		require.Error(t, MountZTAPIWorkbenchRC39VisionMetering(gin.New(), path, user.Id), bound.field)
		capJSON[bound.field] = original
	}
	if version == 3 {
		config["models"], capJSON["max_requests"] = pins[:16], 16
		writeConfig()
		require.Error(t, MountZTAPIWorkbenchRC39VisionMetering(gin.New(), path, user.Id), "V3 requires the whole roster")
		config["models"], capJSON["max_requests"] = pins, len(pins)
		writeConfig()
		require.NoError(t, db.Model(&user).Update("username", "wrong-qa").Error)
		require.Error(t, MountZTAPIWorkbenchRC39VisionMetering(gin.New(), path, user.Id), "same UID with wrong username")
		require.NoError(t, db.Model(&user).Update("username", "rc40v9cb86cefdd").Error)
		prior := model.ZTAPIWorkbenchTask{ID: uuid.NewString(), UserID: user.Id, Model: vectors[0].public,
			LimitQuota: int64(taskLimit), PilotBatchID: "b93ad48a-66c4-43bf-b871-d463f223c4f9"}
		require.NoError(t, db.Create(&prior).Error)
		require.Error(t, MountZTAPIWorkbenchRC39VisionMetering(gin.New(), path, user.Id), "V2 UID cannot be reused by renaming it")
		require.NoError(t, db.Delete(&prior).Error)
	}
	if version == 4 {
		config["models"], capJSON["max_requests"] = pins[:1], 1
		writeConfig()
		require.Error(t, MountZTAPIWorkbenchRC39VisionMetering(gin.New(), path, user.Id), "must pin both routes")
		capJSON["max_requests"] = 2
		other := pins[0]
		other.Model, other.ChannelID, other.UpstreamOrigin = "zt-gpt-6.1-terra", 7, xcloud
		e := *other.Execution
		e.SourceModel, e.UpstreamModel, e.ClientProtocol, e.UpstreamProtocol = "gpt-6.1-terra", "gpt-6.1-terra", "responses", "responses"
		other.Execution = &e
		config["models"] = []WorkbenchAcceptanceModel{other, pins[1]}
		writeConfig()
		require.Error(t, MountZTAPIWorkbenchRC39VisionMetering(gin.New(), path, user.Id), "an otherwise valid HD route cannot enter V4")
		config["models"] = pins
		writeConfig()
		require.NoError(t, db.Model(&user).Update("username", "wrong-qa").Error)
		require.Error(t, MountZTAPIWorkbenchRC39VisionMetering(gin.New(), path, user.Id), "same UID with wrong username")
		require.NoError(t, db.Model(&user).Update("username", "rc40vdf4facd81c").Error)
		prior := model.ZTAPIWorkbenchTask{ID: uuid.NewString(), UserID: user.Id, Model: vectors[0].public,
			LimitQuota: int64(taskLimit), PilotBatchID: "9cb86cef-ddcf-4389-8d92-bc05e135c949"}
		require.NoError(t, db.Create(&prior).Error)
		require.Error(t, MountZTAPIWorkbenchRC39VisionMetering(gin.New(), path, user.Id), "V3 UID cannot be reused")
		require.NoError(t, db.Delete(&prior).Error)
	}
	writeConfig()
	engine := mount()
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	client := service.GetHttpClient()
	oldTransport := client.Transport
	t.Cleanup(func() { client.Transport = oldTransport })
	hits := map[string]int{}
	client.Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		if version >= 2 {
			require.LessOrEqual(t, len(body), 65_536)
			require.Contains(t, string(body), rc39HDQuestion)
		}
		var wire struct {
			Model         string `json:"model"`
			MaxTokens     int    `json:"max_tokens"`
			MaxOutput     int    `json:"max_output_tokens"`
			MaxCompletion int    `json:"max_completion_tokens"`
		}
		require.NoError(t, json.Unmarshal(body, &wire))
		v, ok := byUpstream[wire.Model]
		require.True(t, ok, "unexpected upstream %s", wire.Model)
		require.Equal(t, v.origin+v.path, req.URL.String())
		require.Equal(t, "POST", req.Method)
		require.Equal(t, 1, strings.Count(string(body), fixturePNG))
		output := max(wire.MaxOutput, wire.MaxTokens, wire.MaxCompletion)
		require.Positive(t, output)
		require.LessOrEqual(t, output, 1024)
		require.Empty(t, req.Header.Get("X-ZTAPI-Hold"))
		if v.path == "/v1/messages" {
			require.Equal(t, credential(v.channel), req.Header.Get("x-api-key"))
		} else {
			require.Equal(t, "Bearer "+credential(v.channel), req.Header.Get("Authorization"))
		}
		hits[v.public]++
		var sse string
		switch v.path {
		case "/v1/chat/completions":
			sse = fmt.Sprintf("data: {\"id\":\"chatcmpl_fixture\",\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"green\"}}]}\n\ndata: {\"id\":\"chatcmpl_fixture\",\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3,\"total_tokens\":15}}\n\ndata: [DONE]\n\n", v.upstream, v.upstream)
		case "/v1/messages":
			sse = fmt.Sprintf("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"id\":\"msg_fixture\",\"role\":\"assistant\",\"model\":%q,\"content\":[],\"usage\":{\"input_tokens\":12,\"output_tokens\":0}}}\n\n", v.upstream) +
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"green\"}}\n\nevent: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		default:
			sse = fmt.Sprintf("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_fixture\",\"model\":%q,\"status\":\"in_progress\"}}\n\nevent: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"green\"}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_fixture\",\"model\":%q,\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":12,\"output_tokens\":3,\"total_tokens\":15}}}\n\n", v.upstream, v.upstream)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse)), Request: req}, nil
	})
	post := func(route, key, task, hold, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", route, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("X-ZTAPI-Task", task)
		r.Header.Set("X-ZTAPI-Hold", hold)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, r)
		return rec
	}
	route := func(v vector, reserve bool) string {
		if v.client == "messages" {
			if reserve {
				return "/__workbench_budget/messages/reserve"
			}
			return "/__workbench_budget/messages"
		}
		if reserve {
			return "/__workbench_budget/reserve"
		}
		return "/__workbench_budget/responses"
	}
	reserveWithID := func(v vector, key, task, request, wire string) *httptest.ResponseRecorder {
		return post(route(v, true), key, task, "", fmt.Sprintf(`{"task":%q,"request":%q,"model":%q,"legs":[{"stage":"main","wire":%q}]}`, task, request, v.public, wire))
	}
	reserve := func(v vector, key, task, wire string) *httptest.ResponseRecorder {
		return reserveWithID(v, key, task, uuid.NewString(), wire)
	}
	getHold := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var reply struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reply))
		require.Len(t, reply.Holds, 1)
		return reply.Holds[0].ID
	}
	first := vectors[0]
	keyFor := seedKey
	if version >= 3 {
		const keyRoute = "/api/workbench/keys"
		access, err := service.IssueZTAPIAccessToken(user.Id, time.Now())
		require.NoError(t, err)
		otherAccess, err := service.IssueZTAPIAccessToken(peer.Id, time.Now())
		require.NoError(t, err)
		const remote = "127.0.0.1:1100"
		accountReq := func(method, route, body, userAccess string) *httptest.ResponseRecorder {
			return performZTAPIRouterRequest(engine, method, route, body, "Bearer "+userAccess, remote)
		}
		keyPolicy := func(name, public string, quota int) string {
			return fmt.Sprintf(`{"name":%q,"status":1,"expired_time":%d,"remain_quota":%d,"unlimited_quota":false,"model_limits_enabled":true,"model_limits":%q,"group":"","cross_group_retry":false}`,
				name, expires-1, quota, public)
		}
		testKeyUUID := uuid.NewString()
		bad := accountReq(http.MethodPost, keyRoute, keyPolicy("rc39-hd-"+testKeyUUID, first.public, user.Quota), access)
		require.Equal(t, http.StatusForbidden, bad.Code)
		require.Empty(t, bad.Body.String(), "failed mint cannot return a usable relay key")
		denied := reserve(first, access, uuid.NewString(), wires[first.public])
		require.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, denied.Code)
		for _, table := range []any{&model.Token{}, &model.ZTAPIWorkbenchTask{}, &model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPIWorkbenchPilotSpend{}} {
			var n int64
			require.NoError(t, db.Model(table).Count(&n).Error)
			require.Zero(t, n, "rejected mint must not enter reserve: %T", table)
		}
		goodPolicy := keyPolicy("workbench-r37-"+testKeyUUID, first.public, user.Quota)
		require.Equal(t, http.StatusForbidden, accountReq(http.MethodPost, keyRoute, goodPolicy, otherAccess).Code)
		mint := func(name, public string, quota int) string {
			t.Helper()
			created := accountReq(http.MethodPost, keyRoute, keyPolicy(name, public, quota), access)
			require.Equal(t, http.StatusOK, created.Code)
			var reply struct {
				Success bool
				Data    struct {
					ID  int
					Key string
				}
			}
			require.NoError(t, json.Unmarshal(created.Body.Bytes(), &reply))
			require.True(t, reply.Success)
			require.Positive(t, reply.Data.ID)
			require.True(t, common.IsValidZTAPIWorkbenchKey(reply.Data.Key))
			keyPath := fmt.Sprintf("%s/%d", keyRoute, reply.Data.ID)
			read := accountReq(http.MethodGet, keyPath, "", access)
			require.Equal(t, http.StatusOK, read.Code)
			var record struct {
				Success bool
				Data    model.Token
			}
			require.NoError(t, json.Unmarshal(read.Body.Bytes(), &record))
			require.True(t, record.Success)
			require.Equal(t, user.Id, record.Data.UserId)
			require.Equal(t, reply.Data.ID, record.Data.Id)
			require.Equal(t, name, record.Data.Name)
			require.Equal(t, quota, record.Data.RemainQuota)
			require.Equal(t, public, record.Data.ModelLimits)
			require.Equal(t, expires-1, record.Data.ExpiredTime)
			require.Equal(t, common.TokenStatusEnabled, record.Data.Status)
			require.True(t, record.Data.ModelLimitsEnabled)
			require.False(t, record.Data.UnlimitedQuota || record.Data.CrossGroupRetry || record.Data.KeyCopyable)
			require.Empty(t, record.Data.Group)
			require.False(t, strings.Contains(read.Body.String(), reply.Data.Key), "readback must not disclose the task key")
			var stored model.Token
			require.NoError(t, db.Select("workbench_only").Where("id = ? AND user_id = ?", reply.Data.ID, user.Id).Take(&stored).Error)
			require.True(t, stored.WorkbenchOnly, "the persisted scope is deliberately not serialized")
			require.Equal(t, http.StatusForbidden, accountReq(http.MethodGet, keyPath, "", otherAccess).Code)
			return reply.Data.Key
		}
		keys[first.public] = mint("workbench-r37-"+testKeyUUID, first.public, user.Quota)
		keyFor = func(uid int, public string) string {
			require.Equal(t, user.Id, uid)
			var current model.User
			require.NoError(t, db.Select("quota").Where("id = ?", uid).Take(&current).Error)
			return mint("workbench-r37-"+uuid.NewString(), public, current.Quota)
		}
		for _, v := range vectors[1:] {
			keys[v.public] = keyFor(user.Id, v.public)
		}
	}
	originalDigest := pins[0].Execution.ImageProbeBodySHA256
	// Even an exact configured body cannot grant authorization for the wrong fixture.
	modified := strings.Replace(wires[first.public], fixturePNG, "UklGRhoAAABXRUJQVlA4TA4AAAAvAUAAAAcQEf0PRET/Aw==", 1)
	modified = strings.Replace(modified, `"image/png"`, `"image/webp"`, 1)
	rejected := []string{modified}
	if version == 1 {
		hdFixture, err := os.ReadFile(filepath.Join("testdata", "rc39-vision-hd", "fixture-2048x2048.png"))
		require.NoError(t, err)
		rejected = append(rejected, rc39HDWire(t, first.public, first.client, base64.StdEncoding.EncodeToString(hdFixture)))
	} else {
		wire := wires[first.public]
		rejected = append(rejected,
			strings.Replace(wire, fixturePNG, rc39FixturePNG, 1),
			wire+strings.Repeat(" ", 65_537-len(wire)),
			strings.Replace(wire, `"max_tokens":1024`, `"max_tokens":1025`, 1),
			strings.Replace(wire, `"type":"base64"},"type":"image"}`, `"type":"base64"},"type":"image"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"`+fixturePNG+`"}}`, 1),
		)
	}
	for _, rejectedWire := range rejected {
		require.NotEqual(t, wires[first.public], rejectedWire)
		pins[0].Execution.ImageProbeBodySHA256 = common.HashZTAPIKey(rejectedWire)
		writeConfig()
		engine = mount()
		require.GreaterOrEqual(t, reserve(first, keys[first.public], uuid.NewString(), rejectedWire).Code, 400)
	}
	require.Empty(t, hits)
	pins[0].Execution.ImageProbeBodySHA256 = originalDigest
	writeConfig()
	engine = mount()
	if version < 3 {
		require.Equal(t, http.StatusForbidden, reserve(first, keyFor(peer.Id, first.public), uuid.NewString(), wires[first.public]).Code)
	}
	require.NoError(t, db.Model(&user).Update("role", common.RoleAdminUser).Error)
	require.Equal(t, http.StatusForbidden, reserve(first, keys[first.public], uuid.NewString(), wires[first.public]).Code)
	require.NoError(t, db.Model(&user).Updates(map[string]any{"role": common.RoleCommonUser, "group": "test"}).Error)
	require.Equal(t, http.StatusForbidden, reserve(first, keys[first.public], uuid.NewString(), wires[first.public]).Code)
	require.NoError(t, db.Model(&user).Update("group", "default").Error)
	for _, v := range vectors {
		t.Run(v.public, func(t *testing.T) {
			public, task := v.public, uuid.NewString()
			if model.XcloudSampleRouteMatches(v.source, v.channel) {
				if v.public == "zt-gpt-6.1-terra" {
					hold := getHold(reserve(v, keys[public], uuid.NewString(), wires[public]))
					var row model.ZTAPIRequestSettlement
					require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
					denied := post(route(v, false), keys[public], row.WorkbenchTaskID, hold, wires[public])
					require.GreaterOrEqual(t, denied.Code, 400, denied.Body.String())
					require.Zero(t, hits[public])
				}
				require.NoError(t, model.ObserveXcloudSamplePoll(db, v.source, v.channel, common.HashZTAPIKey(credential(v.channel)), time.Now()))
			}
			request := uuid.NewString()
			hold := getHold(reserveWithID(v, keys[public], task, request, wires[public]))
			if releaseUnsent && public == first.public {
				require.Equal(t, hold, getHold(reserveWithID(v, keys[public], task, request, wires[public])), "a lost reserve response cannot burn a second slot")
				released := post("/__workbench_budget/release", keys[public], task, hold, fmt.Sprintf(`{"task":%q,"hold":%q}`, task, hold))
				require.Equal(t, http.StatusOK, released.Code, released.Body.String())
				require.Equal(t, http.StatusConflict, reserveWithID(v, keys[public], task, request, wires[public]).Code)
				require.Equal(t, http.StatusConflict, reserve(v, keyFor(user.Id, public), uuid.NewString(), wires[public]).Code)
				require.GreaterOrEqual(t, post(route(v, false), keys[public], task, hold, wires[public]).Code, 400)
				require.Zero(t, hits[public])
				return
			}
			changed := strings.Replace(wires[public], question, "Read this image", 1)
			require.GreaterOrEqual(t, post(route(v, false), keys[public], task, hold, changed).Code, 400)
			require.Zero(t, hits[public])
			rec := post(route(v, false), keys[public], task, hold, wires[public])
			require.Equal(t, 200, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "green")
			require.Equal(t, 1, hits[public])
			var row model.ZTAPIRequestSettlement
			require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
			require.True(t, row.Dispatched)
			if version >= 2 {
				var scope model.ZTAPIWorkbenchTask
				require.NoError(t, db.Where("id = ?", task).Take(&scope).Error)
				batch := "b93ad48a-66c4-43bf-b871-d463f223c4f9"
				if version == 3 {
					batch = "9cb86cef-ddcf-4389-8d92-bc05e135c949"
				} else if version == 4 {
					batch = "df4facd8-1c6c-4da1-91b5-5b368a2a7b5d"
				}
				require.Equal(t, batch, scope.PilotBatchID)
			}
			require.Equal(t, model.ZTAPISettlementSettled, row.Status)
			require.Positive(t, row.ChargedQuota)
		})
	}
	wantAttempts := len(vectors)
	if releaseUnsent {
		wantAttempts--
	}
	require.Len(t, hits, wantAttempts)
	connection, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, connection.Close())
	db, err = gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	reopened, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = reopened.Close() })
	model.DB, model.LOG_DB = db, db
	model.InvalidateZTAPIAliasCache()
	capJSON["expires_at"] = expires + 1
	writeConfig()
	require.Error(t, MountZTAPIWorkbenchRC39VisionMetering(gin.New(), path, user.Id), "expiry cannot be extended after restart")
	capJSON["expires_at"] = expires
	writeConfig()
	engine = mount() // Fresh router and SQLite connection, all new task/key identifiers.
	retryKey := keyFor(user.Id, first.public)
	require.True(t, retryKey != keys[first.public], "replay test must use a fresh task key")
	retry := reserve(first, retryKey, uuid.NewString(), wires[first.public])
	require.GreaterOrEqual(t, retry.Code, 400, retry.Body.String())
	if releaseUnsent {
		require.Zero(t, hits[first.public])
	} else {
		require.Equal(t, 1, hits[first.public])
	}
	var attempts int64
	require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Count(&attempts).Error)
	require.EqualValues(t, wantAttempts, attempts)
}
