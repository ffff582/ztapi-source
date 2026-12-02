package relay

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func xcloudChatRequest(t *testing.T, stream bool) (*gin.Context, *rc.RelayInfo, *httptest.ResponseRecorder) {
	t.Helper()
	_, info, _ := guardClaudeRequest(t, "claude-sonnet-5-5", "{}")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"system","content":"brief"},{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object","properties":{}}}}],"max_completion_tokens":4,"stream":%t,"stream_options":{"include_usage":true}}`, info.OriginModelName, stream)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	request, err := helper.GetAndValidateRequest(c, types.RelayFormatOpenAI)
	require.NoError(t, err)
	info.Request, info.RelayFormat = request, types.RelayFormatOpenAI
	info.RelayMode = relayconstant.Path2RelayMode(c.Request.URL.Path)
	info.RequestURLPath = c.Request.URL.Path
	info.IsStream, info.DisablePing = stream, true
	info.SetEstimatePromptTokens(500)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://www.xcloudtoken.com")
	common.SetContextKey(c, constant.ContextKeyChannelId, 4)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, info.ZTAPIPublicationSnapshot.SourceModel)
	return c, info, rec
}

func xcloudChatTransport(t *testing.T, f guardTransport) {
	t.Helper()
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	client := service.GetHttpClient()
	old := client.Transport
	client.Transport = f
	t.Cleanup(func() { client.Transport = old })
}

func TestXcloudChatMessagesRoundTrip(t *testing.T) {
	const source = "claude-sonnet-5-5"
	const key = "offline-chat-fixture"
	const usage = `{"input_tokens":13,"output_tokens":4,"cache_read_input_tokens":5,"cache_creation_input_tokens":38,"cache_creation":{"ephemeral_5m_input_tokens":7,"ephemeral_1h_input_tokens":31}}`
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream_%t", stream), func(t *testing.T) {
			c, info, rec := xcloudChatRequest(t, stream)
			db := setupZTAPIImageBillingChain(t, c, info, 20000, -1)
			require.NoError(t, db.Create(&model.Channel{Id: 4, Name: "offline-claude-max", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled}).Error)
			require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
			common.SetContextKey(c, constant.ContextKeyChannelId, 4)
			common.SetContextKey(c, constant.ContextKeyChannelKey, key)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, source)
			require.NoError(t, model.ObserveXcloudSamplePoll(db, source, 4, fmt.Sprintf("%x", sha256.Sum256([]byte(key))), time.Now()))
			price, err := helper.ModelPriceHelper(c, info, 500, info.Request.GetTokenCountMeta())
			require.NoError(t, err)
			units := map[string]int64{"input_tokens": int64(max(500, common.PreConsumedQuota)), "output_tokens": 4, "cache_read": 0, "cache_write_5m": 0, "cache_write_1h": 0}
			_, hold, err := model.ZTAPIFrozenGuardQuote(info.ZTAPIPublicationSnapshot, 4, units)
			require.NoError(t, err)
			require.EqualValues(t, hold, price.QuotaToPreConsume)
			require.Nil(t, service.PreConsumeBilling(c, price.QuotaToPreConsume, info))
			calls := 0
			xcloudChatTransport(t, func(r *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, "POST", r.Method)
				require.Equal(t, "https://www.xcloudtoken.com/v1/messages", r.URL.String())
				require.Equal(t, key, r.Header.Get("x-api-key"))
				require.Equal(t, "2023-06-01", r.Header.Get("anthropic-version"))
				require.Empty(t, r.Header.Get("Authorization"))
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				get := func(path string) gjson.Result { return gjson.GetBytes(body, path) }
				require.Equal(t, source, get("model").String())
				require.Equal(t, "brief", get("system.0.text").String())
				require.Equal(t, "user", get("messages.0.role").String())
				require.Equal(t, "lookup", get("tools.0.name").String())
				require.Equal(t, "object", get("tools.0.input_schema.type").String())
				require.EqualValues(t, 4, get("max_tokens").Int())
				require.False(t, get("stream_options").Exists())
				require.Equal(t, stream, get("stream").Bool())
				raw := `{"id":"msg_fixture","type":"message","role":"assistant","model":"` + source + `","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":` + usage + `}`
				contentType := "application/json"
				if stream {
					contentType = "text/event-stream"
					raw = "data: " + `{"type":"message_start","message":{"id":"msg_fixture","type":"message","role":"assistant","model":"` + source + `","usage":` + strings.Replace(usage, `"output_tokens":4`, `"output_tokens":1`, 1) + `}}` + "\n\n" +
						"data: " + `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
						"data: " + `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"OK"}}` + "\n\n" +
						"data: " + `{"type":"content_block_stop","index":0}` + "\n\n" +
						"data: " + `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}` + "\n\n" +
						"data: " + `{"type":"message_stop"}` + "\n\n"
				}
				headers := http.Header{"Content-Type": {contentType}, "X-Request-Id": {"offline-chat-bill"}}
				headers.Set(common.RequestIdKey, "offline-chat-bill")
				return &http.Response{StatusCode: 200, Header: headers, Body: io.NopCloser(strings.NewReader(raw))}, nil
			})
			require.Nil(t, TextHelper(c, info))
			require.Equal(t, 1, calls)
			clientBody := rec.Body.String()
			if stream {
				frames := strings.Split(strings.TrimSpace(clientBody), "\n\n")
				require.Equal(t, "data: [DONE]", frames[len(frames)-1])
				var content, finish string
				for _, frame := range frames[:len(frames)-1] {
					data := strings.TrimPrefix(frame, "data: ")
					require.Equal(t, "chat.completion.chunk", gjson.Get(data, "object").String())
					content += gjson.Get(data, "choices.0.delta.content").String()
					finish += gjson.Get(data, "choices.0.finish_reason").String()
					clientBody = data
				}
				require.Equal(t, "OK", content)
				require.Equal(t, "stop", finish)
			} else {
				require.Equal(t, "chat.completion", gjson.Get(clientBody, "object").String())
				require.Equal(t, "OK", gjson.Get(clientBody, "choices.0.message.content").String())
				require.Equal(t, "stop", gjson.Get(clientBody, "choices.0.finish_reason").String())
			}
			require.EqualValues(t, 56, gjson.Get(clientBody, "usage.prompt_tokens").Int())
			require.EqualValues(t, 60, gjson.Get(clientBody, "usage.total_tokens").Int())
			var row model.ZTAPIRequestSettlement
			require.NoError(t, db.Where("request_id = ?", info.RequestId).Take(&row).Error)
			require.Equal(t, model.ZTAPISettlementSettled, row.Status)
			_, expected, err := model.ZTAPIFrozenGuardQuote(info.ZTAPIPublicationSnapshot, 4, map[string]int64{"input_tokens": 13, "output_tokens": 4, "cache_read": 5, "cache_write_5m": 7, "cache_write_1h": 31})
			require.NoError(t, err)
			require.EqualValues(t, expected, row.ChargedQuota)
			require.Equal(t, "anthropic", gjson.Get(row.UsageJSON, "usage_semantic").String())
			require.EqualValues(t, 13, gjson.Get(row.UsageJSON, "prompt_tokens").Int())
			require.Equal(t, "upstream_reported", gjson.Get(row.UsageJSON, "usage_source").String())
			require.EqualValues(t, 31, gjson.GetBytes(info.ZTAPIMetering.RawUsage, "cache_creation.ephemeral_1h_input_tokens").Int())
			require.EqualValues(t, 7, gjson.GetBytes(info.ZTAPIMetering.RawUsage, "cache_creation.ephemeral_5m_input_tokens").Int())
			require.Equal(t, string(types.RelayFormatClaude), info.ZTAPIMetering.UpstreamProtocol)
			require.Equal(t, types.RelayFormatOpenAI, info.RelayFormat)
		})
	}
}

func TestXcloudChatGPTKeepsChatAdaptor(t *testing.T) {
	for _, source := range []string{"gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.2-sol"} {
		public, _, _, err := model.ZTAPIXcloudPublicIdentity20261128(source)
		require.NoError(t, err)
		c, i, _ := xcloudChatRequest(t, false)
		i.OriginModelName = public
		s := i.ZTAPIPublicationSnapshot
		s.SourceModel, s.PublicName, s.AllowedChannelIDs = source, public, []int{7}
		common.SetContextKey(c, constant.ContextKeyChannelId, 7)
		common.SetContextKey(c, constant.ContextKeyOriginalModel, source)
		i.InitChannelMeta(c)
		require.False(t, selectXcloudNativeClaudeMessages(i))
		url, err := GetAdaptor(i.ApiType).GetRequestURL(i)
		require.NoError(t, err)
		require.Equal(t, "https://www.xcloudtoken.com/v1/chat/completions", url)
	}
}

func TestXcloudChatMessagesFinalReservation(t *testing.T) {
	c, info, _ := xcloudChatRequest(t, false)
	info.SetEstimatePromptTokens(6324)
	price, err := helper.ModelPriceHelper(c, info, 6324, info.Request.GetTokenCountMeta())
	require.NoError(t, err)
	b := &nativeGuardBalance{held: price.QuotaToPreConsume, available: price.QuotaToPreConsume}
	info.Billing = b
	xcloudChatTransport(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("unfunded final Messages request reached transport")
		return nil, nil
	})
	for _, overrides := range []map[string]any{
		{"cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"}},
		{"max_tokens": 4096},
		{"system": strings.Repeat("additional context ", 14000)},
	} {
		common.SetContextKey(c, constant.ContextKeyChannelParamOverride, overrides)
		b.target = 0
		apiErr := TextHelper(c, info)
		require.NotNil(t, apiErr)
		require.Equal(t, http.StatusForbidden, apiErr.StatusCode)
		require.Equal(t, types.ErrorCodePreConsumeTokenQuotaFailed, apiErr.GetErrorCode())
		require.Greater(t, b.target, b.held)
	}
	common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"model": "claude-opus-5-5"})
	apiErr := TextHelper(c, info)
	require.NotNil(t, apiErr)
	require.Equal(t, types.ErrorCodeChannelParamOverrideInvalid, apiErr.GetErrorCode())
}

func TestXcloudChatMessagesRejectsWrongHTTP200(t *testing.T) {
	c, info, rec := xcloudChatRequest(t, false)
	info.InitChannelMeta(c)
	require.True(t, selectXcloudNativeClaudeMessages(info))
	body := `{"id":"chatcmpl_fixture","object":"chat.completion","choices":[{"message":{"role":"assistant","content":"OK"}}],"usage":{"prompt_tokens":10,"completion_tokens":1}}`
	_, apiErr := GetAdaptor(info.ApiType).DoResponse(c, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, info)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	require.True(t, types.IsSkipRetryError(apiErr))
	require.Empty(t, rec.Body.String())
}

func TestXcloudChatMessagesScope(t *testing.T) {
	for _, source := range []string{"claude-haiku-5-5", "claude-sonnet-5-5", "claude-fable-5-2"} {
		public, _, _, err := model.ZTAPIXcloudPublicIdentity20261128(source)
		require.NoError(t, err)
		for _, tc := range []struct {
			name   string
			change func(*rc.RelayInfo)
		}{
			{"exact", nil},
			{"wrong supplier group", func(i *rc.RelayInfo) { i.ChannelId = 7; i.ZTAPIPublicationSnapshot.AllowedChannelIDs = []int{7} }},
			{"other SKU", func(i *rc.RelayInfo) {
				i.UpstreamModelName = "claude-opus-5-5"
				i.ZTAPIPublicationSnapshot.SourceModel = i.UpstreamModelName
			}},
			{"wrong public alias", func(i *rc.RelayInfo) { i.OriginModelName = "zt-another" }},
			{"other host", func(i *rc.RelayInfo) { i.ChannelBaseUrl = "https://invalid.test" }},
			{"non-singleton", func(i *rc.RelayInfo) { i.ZTAPIPublicationSnapshot.AllowedChannelIDs = []int{4, 7} }},
			{"legacy completions", func(i *rc.RelayInfo) { i.RelayMode = relayconstant.RelayModeCompletions }},
			{"responses", func(i *rc.RelayInfo) { i.RelayFormat = types.RelayFormatOpenAIResponses }},
			{"unpublished", func(i *rc.RelayInfo) { i.ZTAPIPublicationSnapshot = nil }},
		} {
			t.Run(source+"/"+tc.name, func(t *testing.T) {
				i := &rc.RelayInfo{OriginModelName: public, RelayMode: relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAI,
					ChannelMeta:              &rc.ChannelMeta{ChannelId: 4, ChannelType: constant.ChannelTypeOpenAI, ApiType: constant.APITypeOpenAI, UpstreamModelName: source, ChannelBaseUrl: "https://www.xcloudtoken.com/"},
					ZTAPIPublicationSnapshot: &rc.ZTAPIPublicationSnapshot{PublicationID: 3, Version: 1, PriceSourceID: 4, PriceSourceVersion: 1, PublicName: public, SourceModel: source, AllowedChannelIDs: []int{4}, Modality: "text", PricePolicy: types.ZTAPITokenQuotaGuardPolicyV1}}
				if tc.change != nil {
					tc.change(i)
					require.False(t, selectXcloudNativeClaudeMessages(i))
					require.Equal(t, constant.APITypeOpenAI, i.ApiType)
				} else {
					require.True(t, selectXcloudNativeClaudeMessages(i))
					require.Equal(t, constant.APITypeAnthropic, i.ApiType)
					require.Equal(t, types.RelayFormatOpenAI, i.RelayFormat)
				}
			})
		}
	}
}
