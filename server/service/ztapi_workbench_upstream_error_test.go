package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchUpstreamErrorAllowlist(t *testing.T) {
	known := model.ZTAPIWorkbenchUpstreamError{Type: "invalid_request_error", Code: "invalid_value", Param: "input[3].call_id"}
	for _, tt := range []struct {
		name, body string
		want       model.ZTAPIWorkbenchUpstreamError
	}{
		{"structured only", `{"error":{"type":"invalid_request_error","code":"invalid_value","param":"input[3].call_id","message":"private-prompt","details":{"key":"sk-fixture-secret"}}}`, known},
		{"credential shaped values", `{"error":{"type":"sk-fixture-secret","code":"Bearer.fixture-secret","param":"input[3].sk-fixture-secret"}}`, model.ZTAPIWorkbenchUpstreamError{}},
		{"non scalar fields", `{"error":{"type":{"secret":"fixture"},"code":["fixture"],"param":123456}}`, model.ZTAPIWorkbenchUpstreamError{}},
		{"path with value", `{"error":{"type":"invalid_request_error","param":"input[0].content=https://example.test/private"}}`, model.ZTAPIWorkbenchUpstreamError{Type: "invalid_request_error"}},
		{"extra top level fields", `{"type":"invalid_request_error","code":"invalid_value","param":"input[0]","error":"sk-fixture-secret"}`, model.ZTAPIWorkbenchUpstreamError{}},
		{"non json", "bad response private-prompt", model.ZTAPIWorkbenchUpstreamError{}},
		{"oversized", `{"error":{"param":"input[0]","message":"` + strings.Repeat("x", 32<<10) + `"}}`, model.ZTAPIWorkbenchUpstreamError{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := WithZTAPIWorkbenchUpstreamError(context.Background())
			resp := &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(tt.body))}
			result := RelayErrorHandler(ctx, resp, false)
			status, metadata := ZTAPIWorkbenchUpstreamError(ctx)
			require.Equal(t, http.StatusBadRequest, result.StatusCode)
			require.Equal(t, http.StatusBadRequest, status)
			require.Equal(t, tt.want, metadata)
			stored, err := json.Marshal(metadata)
			require.NoError(t, err)
			require.NotContains(t, string(stored), "fixture-secret")
			require.NotContains(t, string(stored), "private-prompt")
		})
	}
}

func TestZTAPIWorkbenchUpstreamErrorScope(t *testing.T) {
	for _, tc := range []struct {
		ctx    context.Context
		status int
	}{
		{context.Background(), http.StatusBadRequest},
		{WithZTAPIWorkbenchUpstreamError(context.Background()), http.StatusBadGateway},
	} {
		resp := &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(`{"error":{"type":"invalid_request_error","param":"model","message":"fixture"}}`))}
		RelayErrorHandler(tc.ctx, resp, false)
		status, metadata := ZTAPIWorkbenchUpstreamError(tc.ctx)
		require.Zero(t, status)
		require.Equal(t, model.ZTAPIWorkbenchUpstreamError{}, metadata)
	}
}
