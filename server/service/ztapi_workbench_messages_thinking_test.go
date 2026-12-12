package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const workbenchThinkingBlock = `{"type":"thinking","thinking":"","signature":"sig+/="}`
const workbenchRedactedBlock = `{"type":"redacted_thinking","data":"opaque+/="}`

func workbenchThinkingFixture(public string) string {
	wire := strings.Replace(workbenchMessagesFixture, `"zt-claude-sonnet-5"`, `"`+public+`"`, 1)
	return strings.Replace(wire, `[{"type":"tool_use"`, `[`+workbenchThinkingBlock+`,`+workbenchRedactedBlock+`,{"type":"tool_use"`, 1)
}

func TestZTAPIWorkbenchThinkingExactMessagesWire(t *testing.T) {
	const public = "zt-claude-sonnet-5"
	wire := workbenchThinkingFixture(public)
	for _, data := range []string{wire, strings.Replace(wire, `"thinking":""`, `"thinking":" summary\n<>& "`, 1)} {
		output, err := ZTAPIWorkbenchMessagesOutput([]byte(data), public)
		require.NoError(t, err)
		require.Equal(t, 1024, output)
	}
	for name, replacement := range map[string]string{
		"missing thinking":  `{"type":"thinking","signature":"ok"}`,
		"missing signature": `{"type":"thinking","thinking":""}`,
		"null thinking":     `{"type":"thinking","thinking":null,"signature":"ok"}`,
		"number thinking":   `{"type":"thinking","thinking":1,"signature":"ok"}`,
		"empty signature":   `{"type":"thinking","thinking":"","signature":""}`,
		"case alias":        `{"type":"thinking","Thinking":"","signature":"ok"}`,
		"duplicate":         `{"type":"thinking","thinking":"","signature":"ok","signature":"different"}`,
		"extra null":        `{"type":"thinking","thinking":"","signature":"ok","cache_control":null}`,
		"mixed fields":      `{"type":"thinking","thinking":"","signature":"ok","data":"opaque"}`,
		"missing data":      `{"type":"redacted_thinking"}`,
		"null data":         `{"type":"redacted_thinking","data":null}`,
		"empty data":        `{"type":"redacted_thinking","data":" "}`,
		"extra data key":    `{"type":"redacted_thinking","data":"opaque","signature":"ok"}`,
		"on a text block":   `{"type":"text","text":"ok","signature":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ZTAPIWorkbenchMessagesOutput([]byte(strings.Replace(wire, workbenchThinkingBlock, replacement, 1)), public)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
		})
	}
	for name, data := range map[string]string{
		"user":        strings.Replace(wire, `"Read the fixture"`, `[`+workbenchThinkingBlock+`,`+workbenchRedactedBlock+`]`, 1),
		"system":      strings.Replace(wire, `{"type":"text","text":"Use local tools","cache_control":{"type":"ephemeral"}}`, workbenchThinkingBlock, 1),
		"tool result": strings.Replace(wire, `{"type":"text","text":"fixture"}`, workbenchRedactedBlock, 1),
		"top-level":   strings.Replace(wire, `"stream":true`, `"stream":true,"thinking":{"type":"adaptive"}`, 1),
		"wire cap":    strings.Replace(wire, `sig+/=`, strings.Repeat("x", ZTAPIWorkbenchMaxWire), 1),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ZTAPIWorkbenchMessagesOutput([]byte(data), public)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
		})
	}
}

func TestZTAPIWorkbenchThinkingNativePreflightAndOutbound(t *testing.T) {
	const task, hold = "9f1039cf-53b8-442d-af65-550f68a156fe", "8194d472-e6be-4453-87b3-abfc60db22b1"
	const public, upstream = model.ZTAPIWorkbenchNativeSonnetModel, model.ZTAPIWorkbenchNativeSonnetSource
	const origin = "https://provider.invalid"
	snapshot, _ := workbenchVisionPolicy(t, types.RelayFormatClaude)
	snapshot.PublicationID, snapshot.Version = 1, 1
	snapshot.PublicName, snapshot.SourceModel = public, upstream
	snapshot.AllowedChannelIDs = []int{model.ZTAPIWorkbenchNativeSonnetChannel}
	pin := model.ZTAPIWorkbenchExecution{Role: "project", SourceModel: upstream, UpstreamModel: upstream, ClientProtocol: "messages", UpstreamProtocol: "messages",
		PriceSourceID: snapshot.PriceSourceID, PriceSourceVersion: snapshot.PriceSourceVersion, PinnedChannelID: snapshot.AllowedChannelIDs[0]}
	wire := workbenchThinkingFixture(public)
	makeContext := func(data string, protocol string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, model.ZTAPIWorkbenchMessagesPath, strings.NewReader(data))
		c.Request.Header.Set("Content-Type", "application/json")
		if protocol != "" {
			execution := pin
			execution.UpstreamProtocol = protocol
			c.Request = c.Request.WithContext(model.WithZTAPIWorkbenchExecution(c.Request.Context(), execution))
		}
		relaycommon.SetZTAPIPublicationSnapshot(c, snapshot)
		BindZTAPIWorkbenchMessagesHold(c, task, hold)
		t.Cleanup(func() { common.CleanupBodyStorage(c) })
		return c
	}
	for _, protocol := range []string{"", "chat-completions"} {
		c := makeContext(wire, protocol)
		require.NotNil(t, PreflightZTAPIWorkbenchRelay(c, types.RelayFormatClaude))
		c = makeContext(strings.Replace(workbenchMessagesFixture, "zt-claude-sonnet-5", public, 1), protocol)
		require.Nil(t, PreflightZTAPIWorkbenchRelay(c, types.RelayFormatClaude), "legacy text/tool wire")
	}
	c := makeContext(wire, "messages")
	BindZTAPIWorkbenchOpusBeta(c)
	require.NotNil(t, PreflightZTAPIWorkbenchRelay(c, types.RelayFormatClaude))
	c = makeContext(wire, "")
	pilot := model.ZTAPIWorkbenchPilotPolicy{BatchID: "test-native-messages", PublicModel: public, ChannelID: snapshot.AllowedChannelIDs[0]}
	BindZTAPIWorkbenchPilotPolicy(c, pilot)
	require.Nil(t, PreflightZTAPIWorkbenchRelay(c, types.RelayFormatClaude))
	c = makeContext(wire, "")
	pilot.UpstreamPath = model.ZTAPIWorkbenchChatPath
	BindZTAPIWorkbenchPilotPolicy(c, pilot)
	require.NotNil(t, PreflightZTAPIWorkbenchRelay(c, types.RelayFormatClaude))

	db, user, token := setupServiceTokenQuotaTest(t)
	require.NoError(t, db.Model(user).Update("quota", 100000).Error)
	require.NoError(t, db.Model(token).Updates(map[string]any{"unlimited_quota": false, "remain_quota": 100000,
		"expired_time": time.Now().Add(10 * time.Minute).Unix(), "model_limits_enabled": true, "model_limits": public,
		"workbench_only": true}).Error)
	require.NoError(t, db.AutoMigrate(&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPIWorkbenchTask{}))
	frozen, err := common.Marshal(snapshot)
	require.NoError(t, err)
	const output = 1024
	bound := 2*len(wire) + 512
	quote, err := ZTAPIWorkbenchQuote(snapshot, bound, output)
	require.NoError(t, err)
	_, err = model.BeginZTAPIWorkbenchBatch(task, 90000, []model.ZTAPIWorkbenchLeg{{Stage: "child",
		Native: &model.ZTAPIWorkbenchNativeBounds{BodySHA256: common.HashZTAPIKey(wire), OutboundBytes: bound, MaxOutput: output},
		Settlement: model.ZTAPIRequestSettlement{OperationID: hold, RequestID: hold, UserID: user.Id, TokenID: token.Id, PublicModel: public,
			PriceSnapshotJSON: string(frozen), ReservedQuota: quote},
	}})
	require.NoError(t, err)
	c = makeContext(wire, "messages")
	require.Nil(t, PreflightZTAPIWorkbenchRelay(c, types.RelayFormatClaude))
	info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, OriginModelName: public, RelayFormat: types.RelayFormatClaude,
		RequestURLPath: model.ZTAPIWorkbenchMessagesPath, ZTAPIPublicationSnapshot: snapshot, ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId: snapshot.AllowedChannelIDs[0], ChannelType: constant.ChannelTypeOpenAI, ApiType: constant.APITypeAnthropic,
			ChannelBaseUrl: origin, UpstreamModelName: upstream,
		}}
	require.Nil(t, PreConsumeBilling(c, 1, info))
	var in dto.ClaudeRequest
	require.NoError(t, common.Unmarshal([]byte(wire), &in))
	cloned, err := common.DeepCopy(&in)
	require.NoError(t, err)
	cloned.Model = upstream
	blocks, err := cloned.Messages[1].ParseContent()
	require.NoError(t, err)
	for i, want := range []string{workbenchThinkingBlock, workbenchRedactedBlock} {
		encoded, err := common.Marshal(blocks[i])
		require.NoError(t, err)
		require.JSONEq(t, want, string(encoded))
	}
	out, err := common.Marshal(cloned)
	require.NoError(t, err)
	check := func(data string) error {
		req := httptest.NewRequest(http.MethodPost, origin+model.ZTAPIWorkbenchMessagesPath, strings.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		return CheckZTAPIWorkbenchOutbound(info, req)
	}
	require.NoError(t, check(string(out)))
	for name, mutation := range map[string]string{
		"signature": strings.Replace(string(out), "sig+/=", "SIG+/=", 1),
		"data":      strings.Replace(string(out), "opaque+/=", "OPAQUE+/=", 1),
		"prefix":    strings.Replace(string(out), "Use local tools", "Other instructions", 1),
		"dropped":   strings.Replace(string(out), `{"signature":"sig+/=","thinking":"","type":"thinking"},`, "", 1),
		"reordered": strings.NewReplacer(`{"signature":"sig+/=","thinking":"","type":"thinking"}`, workbenchRedactedBlock,
			`{"data":"opaque+/=","type":"redacted_thinking"}`, workbenchThinkingBlock).Replace(string(out)),
	} {
		t.Run(name, func(t *testing.T) {
			require.NotEqual(t, string(out), mutation)
			require.ErrorIs(t, check(mutation), model.ErrZTAPISettlementConflict)
		})
	}
	_, err = ClaudeToOpenAIRequest(*cloned, info)
	require.ErrorContains(t, err, "native Messages")
	info.ApiType = constant.APITypeOpenAI
	require.ErrorIs(t, check(string(out)), model.ErrZTAPISettlementConflict)
}

func TestZTAPIWorkbenchThinkingDoesNotBypassImageAuthorization(t *testing.T) {
	const public, source = model.ZTAPIWorkbenchNativeSonnetModel, model.ZTAPIWorkbenchNativeSonnetSource
	snapshot, _ := workbenchVisionPolicy(t, types.RelayFormatClaude)
	snapshot.PublicName, snapshot.SourceModel = public, source
	snapshot.AllowedChannelIDs = []int{model.ZTAPIWorkbenchNativeSonnetChannel}
	execution := model.ZTAPIWorkbenchExecution{Role: "project", SourceModel: source, UpstreamModel: source, ClientProtocol: "messages", UpstreamProtocol: "messages",
		PriceSourceID: snapshot.PriceSourceID, PriceSourceVersion: snapshot.PriceSourceVersion, PinnedChannelID: snapshot.AllowedChannelIDs[0],
		ImageInputs: model.ZTAPIWorkbenchInlineImageInputs, MaxInputTokensPerImage: 10000, ReceiptSHA256: strings.Repeat("a", 64), ImageReceiptSHA256: strings.Repeat("b", 64)}
	image := workbenchVisionBlock(types.RelayFormatClaude, "image/webp", workbenchVisionWebP)
	wire := []byte(strings.Replace(workbenchThinkingFixture(public), `"Read the fixture"`, `[`+image+`]`, 1))
	_, err := ZTAPIWorkbenchMessagesOutput(wire, public)
	require.Error(t, err)
	capability, ok := ZTAPIWorkbenchImageCapabilityForContext(model.WithZTAPIWorkbenchExecution(context.Background(), execution), snapshot, types.RelayFormatClaude)
	require.True(t, ok)
	authorized, err := ZTAPIWorkbenchAuthorizeImageWire(wire, snapshot, types.RelayFormatClaude, capability)
	require.NoError(t, err)
	require.Equal(t, 1, authorized.ImageCount)
	require.Equal(t, common.HashZTAPIKey(string(wire)), authorized.BodySHA256)
	execution.UpstreamProtocol = "chat-completions"
	capability, ok = ZTAPIWorkbenchImageCapabilityForContext(model.WithZTAPIWorkbenchExecution(context.Background(), execution), snapshot, types.RelayFormatClaude)
	require.True(t, ok)
	_, err = ZTAPIWorkbenchAuthorizeImageWire(wire, snapshot, types.RelayFormatClaude, capability)
	require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
}
