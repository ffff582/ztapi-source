package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchRC50OriginSync33LiveModelsAndLimits(t *testing.T) {
	hub := model.ZTAPIWorkbenchOpusBetaOrigin
	xcloud := model.ZTAPIWorkbenchXcloudOrigin
	makePin := func(id string, ch int, origin, clientProto, upProto, src, up, imgReceipt string, imgFloor int) WorkbenchAcceptanceModel {
		e := &model.ZTAPIWorkbenchExecution{
			Role:               "project",
			ClientProtocol:     clientProto,
			UpstreamProtocol:   upProto,
			SourceModel:        src,
			UpstreamModel:      up,
			PriceSourceID:      1900,
			PriceSourceVersion: 1,
			ReceiptSHA256:      common.HashZTAPIKey("rc50-text-receipt:" + id),
		}
		if imgReceipt != "" {
			e.ImageInputs = model.ZTAPIWorkbenchInlineImageInputs
			e.MaxInputTokensPerImage = imgFloor
			e.ImageReceiptSHA256 = imgReceipt
		}
		return WorkbenchAcceptanceModel{
			Model:            id,
			Version:          1,
			SnapshotID:       1,
			ChannelID:        ch,
			UpstreamOrigin:   origin,
			CredentialSHA256: common.HashZTAPIKey(fmt.Sprintf("cred:%d", ch)),
			Execution:        e,
		}
	}

	live33 := []WorkbenchAcceptanceModel{
		makePin("zt-claude-fable-5", 2, hub, "messages", "chat-completions", "claude-fable-5", "claude-fable-5-hc", "eaf5feadf0695da207d96bb4905c60f08f76b952ff40b94ad506ab7ed1d8c1c4", 6656),
		makePin("zt-claude-fable-5-1", 2, hub, "messages", "chat-completions", "claude-fable-5-1", "claude-fable-5-1-hc", "", 0),
		makePin("zt-claude-fable-5-2", 4, xcloud, "messages", "messages", "claude-fable-5-2", "claude-fable-5-2", "1432d1fd4ae42d824f09006db51e044d01598a967ed525c6a86f0bf7a505372e", 6656),
		makePin("zt-claude-haiku-5.5", 2, hub, "messages", "chat-completions", "claude-haiku-5-5", "claude-haiku-5-5-hc", "", 0),
		makePin("zt-claude-opus-4.6", 2, hub, "messages", "chat-completions", "claude-opus-4-6", "claude-opus-4-6-hc", "04ac91faedb12ce5da59c957a18276b849286184816aec224bed9f677a93c31c", 6656),
		makePin("zt-claude-opus-4.7", 2, hub, "messages", "chat-completions", "claude-opus-4-7", "claude-opus-4-7-hc", "926c816033982186bfb12832752c70611713c971d8c0290ae24a1ef7471285919", 6656),
		makePin("zt-claude-opus-4.8", 2, hub, "messages", "chat-completions", "claude-opus-4-8", "claude-opus-4-8-hc", "6b6d0f5832222e02506c18fd8a67f61c27a9bf38289ad12e4d5fcbabef1dd41d", 6656),
		makePin("zt-claude-opus-5", 2, hub, "messages", "chat-completions", "claude-opus-5", "claude-opus-5-hc", "641493ff8abfd68c9cfad8bb940814d80f062ffc2298c92b5d018ba6b4a0089e", 6656),
		makePin("zt-claude-opus-5.5", 2, hub, "messages", "chat-completions", "claude-opus-5-5", "claude-opus-5-5-hc", "09d41b9982a8f0d89cca5cffea34a3aa74f2d3a91dcbcb3c7e5de3ad60d39fb3", 6656),
		makePin("zt-claude-sonnet-4.6", 2, hub, "messages", "chat-completions", "claude-sonnet-4-6", "claude-sonnet-4-6-hc", "381b5803fea954524ccdd503b6f96047ab91d8c2f101575f8e005e5954eade29", 6656),
		makePin("zt-claude-sonnet-5", 2, hub, "messages", "chat-completions", "claude-sonnet-5", "claude-sonnet-5-hc", "fe74e6116f2f9adf0e25909d291a5741477c77b4cc44d6adf6030a5b0554626f", 6656),
		makePin("zt-claude-sonnet-5.5", 4, xcloud, "messages", "messages", "claude-sonnet-5-5", "claude-sonnet-5-5", "", 0),
		makePin("zt-deepseek-v4-flash", 2, hub, "responses", "chat-completions", "deepseek-v4-flash", "deepseek-v4-flash-prime", "", 0),
		makePin("zt-deepseek-v4-pro", 2, hub, "responses", "chat-completions", "deepseek-v4-pro", "deepseek-v4-pro-prime", "", 0),
		makePin("zt-deepseek-v4.1-flash", 8, xcloud, "responses", "responses", "deepseek-v4.1-flash", "deepseek-v4.1-flash", "", 0),
		makePin("zt-glm-5", 2, hub, "responses", "chat-completions", "glm-5", "glm-5", "", 0),
		makePin("zt-glm-5.1", 2, hub, "responses", "chat-completions", "glm-5.1", "glm-5.1", "", 0),
		makePin("zt-glm-5.2", 2, hub, "responses", "chat-completions", "glm-5.2", "glm-5.2", "", 0),
		makePin("zt-glm-5.3", 2, hub, "responses", "responses", "glm-5.3", "glm-5.3", "", 0),
		makePin("zt-glm-5.3-flash", 2, hub, "responses", "chat-completions", "glm-5.3-flash", "glm-5.3-flash", "", 0),
		makePin("zt-gpt-5.6-luna", 2, hub, "responses", "responses", "gpt-5.6-luna", "gpt-5.6-luna-hc", "", 0),
		makePin("zt-gpt-5.6-sol", 2, hub, "responses", "responses", "gpt-5.6-sol", "gpt-5.6-sol-hc", "", 0),
		makePin("zt-gpt-5.6-terra", 2, hub, "responses", "responses", "gpt-5.6-terra", "gpt-5.6-terra-hc", "", 0),
		makePin("zt-gpt-6-astra", 2, hub, "responses", "responses", "gpt-6-astra", "gpt-6-astra-hc", "", 0),
		makePin("zt-gpt-6-luna", 2, hub, "responses", "responses", "gpt-6-luna", "gpt-6-luna-hc", "", 0),
		makePin("zt-gpt-6-sol", 2, hub, "responses", "responses", "gpt-6-sol", "gpt-6-sol-hc", "", 0),
		makePin("zt-gpt-6.1-sol", 2, hub, "responses", "responses", "gpt-6.1-sol", "gpt-6.1-sol-hc", "d5752aef5cf59ed7dd6a280e2c80dff8d6b26ca7e52bf418fcbe7e0592fb921d", 4784),
		makePin("zt-gpt-6.1-terra", 2, hub, "responses", "responses", "gpt-6.1-terra", "gpt-6.1-terra-hc", "", 0),
		makePin("zt-gpt-6.2-astra", 2, hub, "responses", "responses", "gpt-6.2-astra", "gpt-6.2-astra-hc", "", 0),
		makePin("zt-gpt-6.2-sol", 2, hub, "responses", "responses", "gpt-6.2-sol", "gpt-6.2-sol-hc", "", 0),
		makePin("zt-kimi-k3", 2, hub, "responses", "chat-completions", "kimi-k3", "kimi-k3-prime", "", 0),
		makePin("zt-kimi-k3.1-pro", 2, hub, "responses", "chat-completions", "kimi-k3.1-pro", "kimi-k3.1-pro-prime", "", 0),
		makePin("zt-kimi-k3.1-pro-highspeed", 2, hub, "responses", "chat-completions", "kimi-k3.1-pro-highspeed", "kimi-k3.1-pro-highspeed-prime", "", 0),
	}
	// Fix exact canonical receipt for opus-4.7
	live33[5].Execution.ImageReceiptSHA256 = "926c816033982186bfb1832752c70611713c971d8c0290ae24a1ef7471285919"

	require.Len(t, live33, 33)
	require.True(t, validJointPlatformModels(live33))
	cfg := workbenchPilotConfig{
		WorkbenchAcceptanceConfig: WorkbenchAcceptanceConfig{
			TaskLimitQuota: 2147483647,
			Models:         live33,
		},
		DispatchEnabled: true,
		OpusBeta:        true,
		JointExecution:  true,
		AllActiveUsers:  true,
	}
	p, err := newWorkbenchPolicy(cfg.WorkbenchAcceptanceConfig, true, true)
	require.NoError(t, err)
	for _, m := range live33 {
		require.NotEmpty(t, jointWorkbenchProvider(m, model.ZTAPIWorkbenchPilotPolicy{}, time.Now()), m.Model)
	}

	prevSecret := common.CryptoSecret
	common.CryptoSecret = "rc50-test-crypto-secret-for-messages-resume"
	t.Cleanup(func() { common.CryptoSecret = prevSecret })

	engine := gin.New()
	mountWorkbenchFirstPartyPilot(engine, cfg, p, model.ZTAPIWorkbenchPilotPolicy{})
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/ztapi-workbench", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var manifest map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &manifest))
	require.Equal(t, float64(10800), manifest["task_key_ttl_seconds"])
	require.Equal(t, float64(192), manifest["messages_tool_limit"])
	require.Equal(t, "readonly-v1", manifest["stream_resume"])
	require.Equal(t, "readonly-v1", manifest["messages_stream_resume"])
	require.Equal(t, "slot-v1", manifest["zk_sync"])

	// Verify 192 Messages tools pass and 193 fail
	msgTools := make([]string, 192)
	for i := range msgTools {
		msgTools[i] = fmt.Sprintf(`{"name":"mcp__ztapi_extension_%d","input_schema":{"type":"object"}}`, i+1)
	}
	msgWire192 := fmt.Sprintf(`{"model":"zt-claude-sonnet-5","max_tokens":1024,"stream":true,"tools":[%s],"messages":[{"role":"user","content":"hi"}]}`, strings.Join(msgTools, ","))
	out, err := service.ZTAPIWorkbenchMessagesOutput([]byte(msgWire192), "zt-claude-sonnet-5")
	require.NoError(t, err)
	require.Equal(t, 1024, out)

	msgTools193 := append(msgTools, `{"name":"mcp__ztapi_extension_193","input_schema":{"type":"object"}}`)
	msgWire193 := fmt.Sprintf(`{"model":"zt-claude-sonnet-5","max_tokens":1024,"stream":true,"tools":[%s],"messages":[{"role":"user","content":"hi"}]}`, strings.Join(msgTools193, ","))
	_, err = service.ZTAPIWorkbenchMessagesOutput([]byte(msgWire193), "zt-claude-sonnet-5")
	require.Error(t, err)

	// Verify 192 Responses tools & 300 history items pass
	respTools := make([]string, 192)
	for i := range respTools {
		respTools[i] = fmt.Sprintf(`{"type":"function","name":"tool_%d","parameters":{"type":"object"}}`, i+1)
	}
	respItems := []string{`{"role":"user","content":"start"}`}
	for i := 1; i <= 150; i++ {
		respItems = append(respItems,
			fmt.Sprintf(`{"type":"function_call","name":"tool_1","call_id":"call_%d","arguments":"{}"}`, i),
			fmt.Sprintf(`{"type":"function_call_output","call_id":"call_%d","output":"ok"}`, i),
		)
	}
	respWire := fmt.Sprintf(`{"model":"zt-gpt-6.2-sol","stream":true,"store":false,"max_output_tokens":1024,"tools":[%s],"input":[%s]}`,
		strings.Join(respTools, ","), strings.Join(respItems, ","))
	out, err = service.ZTAPIWorkbenchWireOutput([]byte(respWire), "zt-gpt-6.2-sol")
	require.NoError(t, err)
	require.Equal(t, 1024, out)
}
