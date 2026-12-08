package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAliasModelRoutesAcceptNativeAnthropicAndGeminiCredentials(t *testing.T) {
	tests := []struct {
		name         string
		target       string
		wantProtocol string
		wantBody     string
		configure    func(*http.Request, string)
	}{
		{
			name:         "double v1 models with Anthropic x-api-key",
			target:       "/v1/v1/models",
			wantProtocol: "anthropic",
			wantBody:     `"first_id"`,
			configure: func(r *http.Request, key string) {
				r.Header.Set("x-api-key", key)
				r.Header.Set("anthropic-version", "2023-06-01")
			},
		},
		{
			name:         "explicit anthropic v1 models with x-api-key without anthropic-version",
			target:       "/v1/anthropic/v1/models",
			wantProtocol: "anthropic",
			wantBody:     `"first_id"`,
			configure: func(r *http.Request, key string) {
				r.Header.Set("x-api-key", key)
			},
		},
		{
			name:         "double v1 models with Gemini query key",
			target:       "/v1/v1/models",
			wantProtocol: "gemini",
			wantBody:     `"models"`,
			configure: func(r *http.Request, key string) {
				q := r.URL.Query()
				q.Set("key", key)
				r.URL.RawQuery = q.Encode()
			},
		},
		{
			name:         "double v1beta models with Gemini x-goog-api-key",
			target:       "/v1beta/v1beta/models",
			wantProtocol: "gemini",
			wantBody:     `"models"`,
			configure: func(r *http.Request, key string) {
				r.Header.Set("x-goog-api-key", key)
			},
		},
		{
			name:         "v1/v1beta models with Gemini query key",
			target:       "/v1/v1beta/models",
			wantProtocol: "gemini",
			wantBody:     `"models"`,
			configure: func(r *http.Request, key string) {
				q := r.URL.Query()
				q.Set("key", key)
				r.URL.RawQuery = q.Encode()
			},
		},
		{
			name:         "v1beta/models/:model retrieve single Gemini model",
			target:       "/v1beta/models/zt-gpt-5.5",
			wantProtocol: "gemini",
			wantBody:     `"supportedGenerationMethods"`,
			configure: func(r *http.Request, key string) {
				r.Header.Set("x-goog-api-key", key)
			},
		},
		{
			name:         "v1beta/openai/models retrieve single model",
			target:       "/v1beta/openai/models/zt-gpt-5.5",
			wantProtocol: "openai",
			wantBody:     `"owned_by"`,
			configure: func(r *http.Request, key string) {
				r.Header.Set("Authorization", "Bearer "+key)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fixture := setupModelRouteAuthFixture(t)
			rec := fixture.request(t, tc.target, tc.configure)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, tc.wantProtocol, fixture.protocol)
			require.Contains(t, rec.Body.String(), tc.wantBody)
			assertModelRouteSecretsAbsent(t, fixture, rec, fixture.plaintext)
		})
	}
}

func TestExtendedCompatibilityRelayRoutesReachTokenAuthInsteadOf404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetRelayRouter(engine)
	SetVideoRouter(engine)

	for _, path := range []string{
		"/v1beta/openai/chat/completions",
		"/v1beta/openai/completions",
		"/v1beta/openai/embeddings",
		"/v1beta/v1beta/models/zt-gemini-2.5-pro:generateContent",
		"/v1/v1beta/models/zt-gemini-2.5-pro:generateContent",
		"/v1/v1/rerank",
		"/v1/v1/moderations",
		"/v1/v1/videos",
		"/v1/v1/video/generations",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			require.Equal(t, http.StatusUnauthorized, rec.Code, "%s returned %d: %s", path, rec.Code, rec.Body.String())
		})
	}
}
