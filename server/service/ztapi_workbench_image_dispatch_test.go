package service

import (
	"bytes"
	"encoding/base64"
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
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchImageHoldRequiresPreflightAndPreservesOutboundMedia(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAIResponses, types.RelayFormatClaude} {
		t.Run(string(format), func(t *testing.T) { testWorkbenchImageDispatch(t, format) })
	}
}

func TestZTAPIWorkbenchImageSettlementRequiresReceiptWithinHold(t *testing.T) {
	verified := model.ZTAPIRequestAttempt{HTTPStatus: http.StatusOK, UpstreamRequestID: "req_fixture_123"}
	require.Empty(t, workbenchImagePendingReason(100, 100, verified, nil))
	require.Equal(t, "workbench_wallet_cap_exceeded", workbenchImagePendingReason(100, 101, verified, nil))
	require.Equal(t, "dispatch_evidence_missing", workbenchImagePendingReason(100, 10, verified, model.ErrZTAPISettlementInvalid))
	for _, missing := range []model.ZTAPIRequestAttempt{
		{HTTPStatus: http.StatusOK},
		{HTTPStatus: http.StatusBadRequest, UpstreamRequestID: "req_fixture_123"},
		{HTTPStatus: http.StatusOK, UpstreamRequestID: "not a receipt"},
	} {
		require.Equal(t, "dispatch_evidence_missing", workbenchImagePendingReason(100, 10, missing, nil))
	}
}

func testWorkbenchImageDispatch(t *testing.T, format types.RelayFormat) {
	t.Helper()
	const task, hold = "9f1039cf-53b8-442d-af65-550f68a156fe", "8194d472-e6be-4453-87b3-abfc60db22b1"
	snapshot, cap := workbenchVisionPolicy(t, format)
	path, channel, mode, protocol, upstream := "/v1/responses", 7, relayconstant.RelayModeResponses, "responses", "vision-upstream"
	if format == types.RelayFormatClaude {
		path, channel, mode, protocol, upstream = model.ZTAPIWorkbenchMessagesPath, model.ZTAPIWorkbenchNativeSonnetChannel,
			relayconstant.RelayModeChatCompletions, "messages", model.ZTAPIWorkbenchNativeSonnetSource
		snapshot.PublicName, snapshot.SourceModel, snapshot.AllowedChannelIDs = model.ZTAPIWorkbenchNativeSonnetModel, upstream, []int{channel}
		cap.PublicModel, cap.SourceModel = snapshot.PublicName, snapshot.SourceModel
	}
	wire := func(blocks ...string) []byte {
		return bytes.Replace(workbenchVisionWire(format, blocks...), []byte(workbenchVisionPublic), []byte(snapshot.PublicName), 1)
	}
	db, user, token := setupServiceTokenQuotaTest(t)
	require.NoError(t, db.Model(user).Updates(map[string]any{"quota": 100000, "role": common.RoleCommonUser}).Error)
	require.NoError(t, db.Model(token).Updates(map[string]any{"unlimited_quota": false, "remain_quota": 100000,
		"expired_time": time.Now().Add(10 * time.Minute).Unix(), "model_limits_enabled": true,
		"model_limits": snapshot.PublicName, "workbench_only": true}).Error)
	require.NoError(t, db.AutoMigrate(&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPIWorkbenchTask{}))
	if format == types.RelayFormatClaude {
		require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
		require.NoError(t, model.ObserveXcloudSamplePoll(db, model.ZTAPIWorkbenchNativeSonnetSource, channel, common.HashZTAPIKey("fixture-key"), time.Now()))
	}
	snapshot.PublicationID, snapshot.Version = 1, 1
	pin := model.ZTAPIWorkbenchExecution{Role: "project", SourceModel: snapshot.SourceModel, UpstreamModel: upstream,
		ClientProtocol: protocol, UpstreamProtocol: protocol, ImageInputs: model.ZTAPIWorkbenchInlineImageInputs,
		MaxInputTokensPerImage: cap.MaxInputTokensPerImage, ReceiptSHA256: strings.Repeat("a", 64), ImageReceiptSHA256: strings.Repeat("b", 64),
		PriceSourceID: snapshot.PriceSourceID, PriceSourceVersion: snapshot.PriceSourceVersion}
	png64 := base64.StdEncoding.EncodeToString(workbenchVisionPNGSize(t, 196608))
	first, second := workbenchVisionBlock(format, "image/png", png64), workbenchVisionBlock(format, "image/webp", workbenchVisionWebP)
	raw := wire(first, second)
	// A small amount of original JSON whitespace leaves room for model mapping.
	raw = append(raw, []byte(strings.Repeat(" ", 32))...)
	auth, err := ZTAPIWorkbenchAuthorizeImageWire(raw, snapshot, format, cap)
	require.NoError(t, err)
	require.Greater(t, auth.OutboundBytes, ZTAPIWorkbenchMaxWire)
	price, err := common.Marshal(snapshot)
	require.NoError(t, err)
	_, err = model.BeginZTAPIWorkbenchBatch(task, 90000, []model.ZTAPIWorkbenchLeg{{Stage: "main",
		Native: &auth.ZTAPIWorkbenchNativeBounds, Settlement: model.ZTAPIRequestSettlement{
			OperationID: hold, RequestID: hold, UserID: user.Id, TokenID: token.Id, PublicModel: snapshot.PublicName,
			PriceSnapshotJSON: string(price), ReservedQuota: auth.ReservedQuota,
		}}})
	require.NoError(t, err)
	ctxFor := func(body []byte, pinned bool) (*gin.Context, *relaycommon.RelayInfo) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("POST", path, bytes.NewReader(body))
		ctx.Request.Header.Set("Content-Type", "application/json")
		if pinned {
			ctx.Request = ctx.Request.WithContext(model.WithZTAPIWorkbenchExecution(ctx.Request.Context(), pin))
		}
		ctx.Set("id", user.Id)
		ctx.Set("token_id", token.Id)
		relaycommon.SetZTAPIPublicationSnapshot(ctx, snapshot)
		if format == types.RelayFormatClaude {
			BindZTAPIWorkbenchMessagesHold(ctx, task, hold)
		} else {
			BindZTAPIWorkbenchRelayHold(ctx, task, hold)
		}
		t.Cleanup(func() { common.CleanupBodyStorage(ctx) })
		return ctx, &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, OriginModelName: snapshot.PublicName,
			RelayFormat: format, RelayMode: mode, RequestURLPath: path, ZTAPIPublicationSnapshot: snapshot,
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: channel, ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: "https://provider.invalid",
				ApiKey: "fixture-key", UpstreamModelName: pin.UpstreamModel}}
	}
	for name, body := range map[string][]byte{
		"different original bytes": bytes.TrimSpace(raw),
		"remote URL":               wire(`{"type":"image","source":{"type":"url","url":"https://provider.invalid/image"}}`),
		"oversized body":           make([]byte, ZTAPIWorkbenchMaxImageWire+1),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, _ := ctxFor(body, true)
			require.NotNil(t, PreflightZTAPIWorkbenchRelay(ctx, format))
		})
	}
	ctx, info := ctxFor(raw, false)
	require.Equal(t, http.StatusRequestEntityTooLarge, PreflightZTAPIWorkbenchRelay(ctx, format).StatusCode)
	ctx, _ = ctxFor([]byte("{"), false)
	require.Equal(t, http.StatusBadRequest, PreflightZTAPIWorkbenchRelay(ctx, format).StatusCode)
	ctx, _ = ctxFor(wire(second), false)
	require.Equal(t, http.StatusConflict, PreflightZTAPIWorkbenchRelay(ctx, format).StatusCode)
	ctx, info = ctxFor(raw, true)
	require.Equal(t, http.StatusConflict, PreConsumeBilling(ctx, 10, info).StatusCode, "adopt must not bypass preflight")
	require.Nil(t, PreflightZTAPIWorkbenchRelay(ctx, format))
	require.Nil(t, PreConsumeBilling(ctx, 10, info))
	require.ErrorIs(t, BeginZTAPIBillingAttempt(info, path), model.ErrZTAPISettlementConflict)

	mapModel := func(body []byte) []byte {
		return bytes.Replace(body, []byte(snapshot.PublicName), []byte(pin.UpstreamModel), 1)
	}
	out := func(body []byte) error {
		req := httptest.NewRequest("POST", "https://provider.invalid"+path, bytes.NewReader(mapModel(body)))
		req.Header.Set("Content-Type", "application/json")
		return CheckZTAPIWorkbenchOutbound(info, req)
	}
	changedImage := workbenchVisionBlock(format, "image/webp", workbenchVisionAlphaWebP)
	invalidOut := map[string][]byte{
		"dropped":           wire(first),
		"changed":           wire(first, changedImage),
		"reordered":         wire(second, first),
		"over byte limit":   append(bytes.Clone(raw), []byte(strings.Repeat(" ", 1024))...),
		"over output limit": bytes.Replace(bytes.TrimSpace(raw), []byte(`tokens":64`), []byte(`tokens":65`), 1),
	}
	if format == types.RelayFormatOpenAIResponses {
		invalidOut["changed detail"] = bytes.Replace(raw, []byte(`"auto"`), []byte(`"high"`), 1)
	}
	for name, body := range invalidOut {
		t.Run(name, func(t *testing.T) {
			require.Error(t, out(body))
			require.ErrorIs(t, BeginZTAPIBillingAttempt(info, path), model.ErrZTAPISettlementConflict)
		})
	}
	var attempts int64
	require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Count(&attempts).Error)
	require.Zero(t, attempts)
	require.NoError(t, out(bytes.TrimSpace(raw)))
	require.Error(t, out(wire(second, first)))
	require.ErrorIs(t, BeginZTAPIBillingAttempt(info, path), model.ErrZTAPISettlementConflict)
	require.NoError(t, out(bytes.TrimSpace(raw)))
	require.NoError(t, BeginZTAPIBillingAttempt(info, path))
	require.Error(t, BeginZTAPIBillingAttempt(info, path))
	ctx, _ = ctxFor(raw, true)
	require.Equal(t, http.StatusConflict, PreflightZTAPIWorkbenchRelay(ctx, format).StatusCode)
}

func TestZTAPIWorkbenchOpusImageConversionIsNotEvidenceOfBilling(t *testing.T) {
	snapshot, _ := workbenchVisionPolicy(t, types.RelayFormatClaude)
	snapshot.PublicName, snapshot.SourceModel = model.ZTAPIWorkbenchOpusBetaModel, model.ZTAPIWorkbenchOpusBetaSource
	png64 := base64.StdEncoding.EncodeToString(workbenchVisionPNG(t, 1, 1))
	block := workbenchVisionBlock(types.RelayFormatClaude, "image/png", png64)
	var claude dto.ClaudeRequest
	require.NoError(t, common.Unmarshal(workbenchVisionWire(types.RelayFormatClaude, block), &claude))
	claude.Model = model.ZTAPIWorkbenchOpusBetaMapping
	info := &relaycommon.RelayInfo{ZTAPIPublicationSnapshot: snapshot, OriginModelName: snapshot.PublicName,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: claude.Model}}
	chat, err := ClaudeToOpenAIRequest(claude, info)
	require.NoError(t, err)
	require.Len(t, chat.Messages, 1)
	require.Len(t, chat.Messages[0].ParseContent(), 1)
	image := chat.Messages[0].ParseContent()[0]
	require.Equal(t, "image_url", image.Type)
	require.Equal(t, "data:image/png;base64,"+png64, image.GetImageMedia().Url)

	usage := &dto.Usage{UsageSemantic: "openai", UsageSource: "upstream_reported", PromptTokens: 700, CompletionTokens: 10, TotalTokens: 710}
	require.False(t, relaycommon.ValidateZTAPIUsageDimensions(nil, info, usage).Pending)
	usage.PromptTokensDetails.ImageTokens = 600
	dimensions := relaycommon.ValidateZTAPIUsageDimensions(nil, info, usage)
	require.True(t, dimensions.Pending)
	require.Equal(t, []string{"image_input_tokens"}, dimensions.MissingDimensions)
}
