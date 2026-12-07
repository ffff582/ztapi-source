package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCORSBrowserPreflightCompliesWithFetchSpec(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(CORS())
	engine.POST("/v1/chat/completions", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	req := httptest.NewRequest(http.MethodOptions, "/v1/chat/completions", nil)
	req.Header.Set("Origin", "https://app.nextchat.dev")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "authorization, content-type, x-stainless-os, anthropic-version")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Equal(t, "*", rec.Header().Get("Access-Control-Allow-Origin"))
	require.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"), "wildcard origin must not emit Allow-Credentials: true")
	allowHeaders := strings.ToLower(rec.Header().Get("Access-Control-Allow-Headers"))
	require.NotEqual(t, "*", allowHeaders, "Authorization is not matched by wildcard * in Fetch spec")
	for _, expected := range []string{"authorization", "content-type", "x-api-key", "anthropic-version", "x-goog-api-key", "x-stainless-os"} {
		require.Contains(t, allowHeaders, expected)
	}
}
