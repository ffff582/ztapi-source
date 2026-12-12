package service

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchReasoningRequiresDeepSeekPin(t *testing.T) {
	const input = `[{"role":"user","content":"fixture"},{"type":"reasoning","content":[{"type":"reasoning_text","text":"private fixture"}]}]`
	wire := func(alias, input string) []byte {
		return []byte(`{"model":"` + alias + `","input":` + input + `,"stream":true,"store":false,"max_output_tokens":1024}`)
	}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/__workbench_budget/reserve", nil)
	price := &relaycommon.ZTAPIPublicationSnapshot{PublicName: model.ZTAPIWorkbenchDeepSeekModel, SourceModel: model.ZTAPIWorkbenchDeepSeekSource,
		PriceSourceID: 1, PriceSourceVersion: 2, AllowedChannelIDs: []int{2}}
	deepSeekWire := wire(price.PublicName, input)
	_, err := ZTAPIWorkbenchPinnedResponsesWireOutput(ctx, deepSeekWire, price)
	require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
	pin := model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "responses",
		SourceModel: price.SourceModel, UpstreamModel: price.SourceModel, PriceSourceID: 1, PriceSourceVersion: 2}
	baseCtx := ctx.Request.Context()
	ctx.Request = ctx.Request.WithContext(model.WithZTAPIWorkbenchExecution(baseCtx, pin))
	output, err := ZTAPIWorkbenchPinnedResponsesWireOutput(ctx, deepSeekWire, price)
	require.NoError(t, err)
	require.Equal(t, 1024, output)
	wrongPrice := price.Clone()
	wrongPrice.PriceSourceVersion++
	_, err = ZTAPIWorkbenchPinnedResponsesWireOutput(ctx, deepSeekWire, wrongPrice)
	require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
	wrongPrice = price.Clone()
	wrongPrice.AllowedChannelIDs = []int{2, 4}
	_, err = ZTAPIWorkbenchPinnedResponsesWireOutput(ctx, deepSeekWire, wrongPrice)
	require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
	gpt := price.Clone()
	gpt.PublicName, gpt.SourceModel = "zt-gpt-6.1-sol", "gpt-6.1-sol"
	gptPin := pin
	gptPin.SourceModel, gptPin.UpstreamModel = gpt.SourceModel, "gpt-6.1-sol-hc"
	ctx.Request = ctx.Request.WithContext(model.WithZTAPIWorkbenchExecution(baseCtx, gptPin))
	_, err = ZTAPIWorkbenchPinnedResponsesWireOutput(ctx, wire(gpt.PublicName, input), gpt)
	require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
	_, err = ZTAPIWorkbenchPinnedResponsesWireOutput(ctx, wire(gpt.PublicName, `"standard GPT request"`), gpt)
	require.NoError(t, err)
	ctx.Request = ctx.Request.WithContext(model.WithZTAPIWorkbenchExecution(baseCtx, pin))
	BindZTAPIWorkbenchPilotPolicy(ctx, model.ZTAPIWorkbenchPilotPolicy{Native: true, MeteringSample: true})
	_, err = ZTAPIWorkbenchPinnedResponsesWireOutput(ctx, deepSeekWire, price)
	require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
	pin.UpstreamProtocol = "chat-completions"
	ctx.Request = ctx.Request.WithContext(model.WithZTAPIWorkbenchExecution(baseCtx, pin))
	BindZTAPIWorkbenchPilotPolicy(ctx, model.ZTAPIWorkbenchPilotPolicy{Native: true})
	_, err = ZTAPIWorkbenchPinnedResponsesWireOutput(ctx, deepSeekWire, price)
	require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
}

func TestZTAPIWorkbenchDeepSeekOutboundBindsInputAndDedicatedRoute(t *testing.T) {
	const input = `[{"type":"reasoning", "content":[{"type":"reasoning_text","text":"first <&>"}]}]`
	const body = `{"model":"deepseek-v4-pro","input":` + input + `,"stream":true,"store":false,"max_output_tokens":1024}`
	const origin = model.ZTAPIWorkbenchDeepSeekOrigin
	const endpoint = origin + "/v1/responses"
	row := &model.ZTAPIRequestSettlement{PublicModel: model.ZTAPIWorkbenchDeepSeekModel, WorkbenchTaskID: "fixture",
		WorkbenchOutboundMax: 4096, WorkbenchOutputMax: 1024}
	info := &relaycommon.RelayInfo{
		Billing:     &ztapiDurableBilling{row: row, workbenchNativeDeepSeek: true, workbenchDeepSeekInput: json.RawMessage(input)},
		RelayFormat: types.RelayFormatOpenAIResponses,
		ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{PublicName: row.PublicModel, SourceModel: model.ZTAPIWorkbenchDeepSeekSource,
			AllowedChannelIDs: []int{model.ZTAPIWorkbenchDeepSeekChannel}},
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 2, ChannelType: constant.ChannelTypeOpenAI,
			ChannelBaseUrl: origin, UpstreamModelName: model.ZTAPIWorkbenchDeepSeekSource},
	}
	for _, tc := range []struct {
		name, base, url, wire string
		channel               int
		want                  error
	}{
		{"exact", origin, endpoint, body, 2, nil},
		{"changed reasoning", origin, endpoint, strings.Replace(body, "first", "other", 1), 2, model.ErrZTAPISettlementConflict},
		{"removed reasoning", origin, endpoint, strings.Replace(body, input, `"fixture"`, 1), 2, model.ErrZTAPISettlementConflict},
		{"wrong channel", origin, endpoint, body, 4, model.ErrZTAPISettlementConflict},
		{"wrong origin", "https://other.invalid/hub", "https://other.invalid/hub/v1/responses", body, 2, model.ErrZTAPISettlementConflict},
		{"wrong path", "https://ai.yunxinapi.com", "https://ai.yunxinapi.com/v1/responses", body, 2, model.ErrZTAPISettlementConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info.ChannelBaseUrl, info.ChannelId = tc.base, tc.channel
			req := httptest.NewRequest(http.MethodPost, tc.url, strings.NewReader(tc.wire))
			req.Header.Set("Content-Type", "application/json")
			err := CheckZTAPIWorkbenchOutbound(info, req)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
				return
			}
			require.NoError(t, err)
			out, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, body, string(out))
		})
	}
}

func TestZTAPIWorkbenchHubOutboundKeepsExactBinding(t *testing.T) {
	const source, mapped = "claude-opus-5-5", "claude-opus-5-5-hc"
	const provider = "https://provider.invalid"
	const endpoint = provider + model.ZTAPIWorkbenchHubChatPath
	const wire = `{"model":"claude-opus-5-5-hc","messages":[{"role":"user","content":"fixture"}],"stream":true,"stream_options":{"include_usage":true},"max_tokens":256}`
	row := &model.ZTAPIRequestSettlement{UserID: 199, WorkbenchTaskID: "fixture-task",
		PublicModel: "zt-claude-opus-5.5", WorkbenchOutboundMax: 1024, WorkbenchOutputMax: 256}
	pilot := model.ZTAPIWorkbenchPilotPolicy{BatchID: "fixture-batch", PublicModel: row.PublicModel,
		UserID: row.UserID, ChannelID: 2, UpstreamPath: model.ZTAPIWorkbenchChatPath,
		WirePath: model.ZTAPIWorkbenchHubChatPath, UpstreamModel: mapped}
	info := &relaycommon.RelayInfo{
		Billing: &ztapiDurableBilling{row: row, pilot: pilot}, RelayFormat: types.RelayFormatClaude,
		ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{SourceModel: source},
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 2, ChannelType: constant.ChannelTypeOpenAI,
			ChannelBaseUrl: provider + "/hub", UpstreamModelName: mapped},
	}
	for _, tc := range []struct {
		name, target, body, upstream string
		channel                      int
		allow                        bool
	}{
		{"exact", endpoint, wire, mapped, 2, true},
		{"other-host", "https://other.invalid" + model.ZTAPIWorkbenchHubChatPath, wire, mapped, 2, false},
		{"other-path", provider + model.ZTAPIWorkbenchChatPath, wire, mapped, 2, false},
		{"encoded-path", provider + "/%68ub" + model.ZTAPIWorkbenchChatPath, wire, mapped, 2, false},
		{"query", endpoint + "?extra=1", wire, mapped, 2, false},
		{"changed-mapping", endpoint, wire, source, 2, false},
		{"changed-body-model", endpoint, strings.Replace(wire, mapped, source, 1), mapped, 2, false},
		{"wrong-channel", endpoint, wire, mapped, 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.target, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			info.UpstreamModelName, info.ChannelId = tc.upstream, tc.channel
			err := CheckZTAPIWorkbenchOutbound(info, req)
			if tc.allow {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestZTAPIWorkbenchKimiOutboundIsPinnedAndTextOnly(t *testing.T) {
	const origin = "https://ai.yunxinapi.com/hub"
	const source, public, path = "kimi-k2.7-code", "zt-kimi-k2.7-code", "/hub/v1/chat/completions"
	const wire = `{"model":"kimi-k2.7-code","messages":[{"role":"user","content":"fixture"},{"role":"assistant","content":null,"tool_calls":[{"type":"function","id":"call_fixture","function":{"name":"read_fixture","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_fixture","content":"local result"}],"stream":true,"stream_options":{"include_usage":true},"max_tokens":1024,"tools":[{"type":"function","function":{"name":"read_fixture","parameters":{"type":"object"}}}]}`
	for _, tc := range []struct {
		name, body string
		channel    int
		pilot      bool
		want       error
	}{
		{"pinned tool history", wire, 2, true, nil},
		{"missing cap", wire, 2, false, model.ErrZTAPISettlementInvalid},
		{"wrong channel", wire, 8, true, model.ErrZTAPISettlementInvalid},
		{"forged tool result", strings.Replace(wire, `"tool_call_id":"call_fixture"`, `"tool_call_id":"call_other"`, 1), 2, true, model.ErrZTAPISettlementInvalid},
		{"hosted tool", strings.Replace(wire, `"tools":[{"type":"function"`, `"tools":[{"type":"web_search"`, 1), 2, true, model.ErrZTAPISettlementInvalid},
		{"no usage", strings.Replace(wire, `"include_usage":true`, `"include_usage":false`, 1), 2, true, model.ErrZTAPISettlementInvalid},
		{"over output", strings.Replace(wire, `"max_tokens":1024`, `"max_tokens":1025`, 1), 2, true, model.ErrZTAPIWorkbenchBudget},
		{"over wire", wire + strings.Repeat(" ", 1100), 2, true, model.ErrZTAPIWorkbenchBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := &model.ZTAPIRequestSettlement{WorkbenchTaskID: "fixture-task", UserID: 12,
				PublicModel: public, WorkbenchOutputMax: 1024, WorkbenchOutboundMax: 1024}
			billing := &ztapiDurableBilling{row: row}
			if tc.pilot {
				billing.pilot = model.ZTAPIWorkbenchPilotPolicy{BatchID: "fixture-batch", Native: true, MeteringSample: true, UserID: row.UserID,
					ChannelID: 2, PublicModel: public, UpstreamModel: source, WirePath: path}
			}
			info := &relaycommon.RelayInfo{Billing: billing, RelayFormat: types.RelayFormatOpenAIResponses,
				ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{SourceModel: source, PublicName: public, AllowedChannelIDs: []int{2}},
				ChannelMeta: &relaycommon.ChannelMeta{ChannelId: tc.channel, ChannelType: constant.ChannelTypeOpenAI,
					ChannelBaseUrl: origin, UpstreamModelName: source}}
			req := httptest.NewRequest(http.MethodPost, "https://ai.yunxinapi.com"+path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			err := CheckZTAPIWorkbenchOutbound(info, req)
			if tc.want == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tc.want)
			}
		})
	}
}

func TestZTAPIWorkbenchNativeBillingAdoptsHoldAndRecordsSingleAttempt(t *testing.T) {
	db, user, token := setupServiceTokenQuotaTest(t)
	require.NoError(t, db.Model(token).Updates(map[string]any{"unlimited_quota": false, "expired_time": time.Now().Add(10 * time.Minute).Unix(), "model_limits_enabled": true, "model_limits": "zt-model"}).Error)
	require.NoError(t, db.AutoMigrate(&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementFinalizationIntent{}, &model.ZTAPIWorkbenchTask{}))
	const task = "9f1039cf-53b8-442d-af65-550f68a156fe"
	const hold = "8194d472-e6be-4453-87b3-abfc60db22b1"
	const body = `{"model":"zt-model","input":[{"role":"user","content":"hello"}],"stream":true,"store":false,"max_output_tokens":4}`
	snapshot := &relaycommon.ZTAPIPublicationSnapshot{PublicationID: 1, Version: 1, PublicName: "zt-model", SourceModel: "gpt-5.5", Modality: "text", InputPricePerMillion: 1, OutputPricePerMillion: 2, AllowedChannelIDs: []int{7, 8}}
	price, err := common.Marshal(snapshot)
	require.NoError(t, err)
	rows, err := model.BeginZTAPIWorkbenchBatch(task, 100, []model.ZTAPIWorkbenchLeg{{Stage: "main",
		Native:     &model.ZTAPIWorkbenchNativeBounds{BodySHA256: common.HashZTAPIKey(body), OutboundBytes: 4096, MaxOutput: 4},
		Settlement: model.ZTAPIRequestSettlement{OperationID: hold, RequestID: hold, UserID: user.Id, TokenID: token.Id, PublicModel: "zt-model", PriceSnapshotJSON: string(price), ReservedQuota: 20}}})
	require.NoError(t, err)
	ctxFor := func(raw string, price *relaycommon.ZTAPIPublicationSnapshot) (*gin.Context, *relaycommon.RelayInfo) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(raw))
		ctx.Request.Header.Set("Content-Type", "application/json")
		BindZTAPIWorkbenchRelayHold(ctx, task, hold)
		return ctx, &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, OriginModelName: "zt-model", RelayMode: relayconstant.RelayModeResponses, ZTAPIPublicationSnapshot: price,
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 7, ApiKey: "offline-fixture"}}
	}
	changed := snapshot.Clone()
	changed.Version++
	badCtx, bad := ctxFor(body, changed)
	require.NotNil(t, PreConsumeBilling(badCtx, 10, bad))
	require.Nil(t, bad.Billing)
	badCtx, bad = ctxFor(strings.Replace(body, "hello", "other", 1), snapshot)
	require.NotNil(t, PreConsumeBilling(badCtx, 10, bad))
	badCtx, bad = ctxFor(body, snapshot)
	require.NotNil(t, PreConsumeBilling(badCtx, 21, bad))
	ctx, info := ctxFor(body, snapshot)
	require.Nil(t, PreConsumeBilling(ctx, 10, info))
	require.Equal(t, rows[0].RequestID, info.RequestId)
	require.Equal(t, 20, info.Billing.GetPreConsumedQuota())
	info.ChannelBaseUrl = "https://provider.invalid/hub"
	info.UpstreamModelName = "gpt-5.5-mapped"
	for _, tc := range []struct {
		path, model string
		allowed     bool
	}{
		{"/hub/v1/responses", info.UpstreamModelName, true},
		{"/hub/v1/responses", snapshot.SourceModel, false},
		{"/v1/responses", info.UpstreamModelName, false},
		{"/hub/v1/responses?extra=1", info.UpstreamModelName, false},
	} {
		out := httptest.NewRequest("POST", "https://provider.invalid"+tc.path,
			strings.NewReader(strings.Replace(body, "zt-model", tc.model, 1)))
		out.Header.Set("Content-Type", "application/json")
		if tc.allowed {
			require.NoError(t, CheckZTAPIWorkbenchOutbound(info, out))
		} else {
			require.Error(t, CheckZTAPIWorkbenchOutbound(info, out))
		}
	}
	var count int64
	require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	otherCtx, other := ctxFor(body, snapshot)
	require.Nil(t, PreConsumeBilling(otherCtx, 10, other))
	other.ChannelId = 8
	require.NoError(t, db.Model(token).Update("model_limits", "zt-unrelated").Error)
	require.ErrorIs(t, BeginZTAPIBillingAttempt(info, "/v1/responses"), model.ErrZTAPISettlementConflict)
	require.NoError(t, db.Model(token).Update("model_limits", "zt-model").Error)
	require.NoError(t, BeginZTAPIBillingAttempt(info, "/v1/responses"))
	require.ErrorIs(t, BeginZTAPIBillingAttempt(other, "/v1/responses"), model.ErrZTAPISettlementConflict)
	require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, ObserveZTAPIBillingResponse(info, &http.Response{StatusCode: 200, Header: http.Header{"X-Request-Id": []string{"loopback-native-receipt"}}}))
	require.NoError(t, FinishZTAPIBilling(ctx, info))
	var persisted model.ZTAPIRequestSettlement
	require.NoError(t, db.First(&persisted, rows[0].ID).Error)
	require.Equal(t, model.ZTAPISettlementPending, persisted.Status)
	var wallet model.User
	require.NoError(t, db.First(&wallet, user.Id).Error)
	require.Equal(t, 80, wallet.Quota)
}
