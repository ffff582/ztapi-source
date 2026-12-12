package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOaiChatStreamToNonStreamResponsesHandlerAssemblesJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"zt-claude-haiku-5.5","input":"hello"}`))

	sse := strings.Join([]string{
		": keepalive ping",
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"claude-haiku-5-5","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Thinking..."},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"claude-haiku-5-5","choices":[{"index":0,"delta":{"content":"Hello "},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"claude-haiku-5-5","choices":[{"index":0,"delta":{"content":"world!"},"finish_reason":"stop"}]}`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"claude-haiku-5-5","choices":[],"usage":{"prompt_tokens":25,"completion_tokens":18,"total_tokens":43}}`,
		"data: [DONE]",
		"",
	}, "\n")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":        []string{"text/event-stream; charset=utf-8"},
			"X-Oneapi-Request-Id": []string{"202612050400001234567890abcd"},
		},
		Body: io.NopCloser(strings.NewReader(sse)),
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "zt-claude-haiku-5.5",
		IsStream:        false,
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-haiku-5-5"},
	}

	usage, apiErr := OaiChatStreamToNonStreamResponsesHandler(c, info, resp, map[string]bool{})
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.Equal(t, 25, usage.PromptTokens)
	require.Equal(t, 18, usage.CompletionTokens)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Header().Get("Content-Type"), "application/json")
	require.NotContains(t, rec.Header().Get("Content-Type"), "text/event-stream")

	var body map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, "response", body["object"])
	require.Equal(t, "completed", body["status"])
	require.Equal(t, "zt-claude-haiku-5.5", body["model"])
	outputs, ok := body["output"].([]any)
	require.True(t, ok)
	require.Len(t, outputs, 2)
	msg := outputs[1].(map[string]any)
	require.Equal(t, "message", msg["type"])
	content := msg["content"].([]any)[0].(map[string]any)
	require.Equal(t, "Hello world!", content["text"])
}
