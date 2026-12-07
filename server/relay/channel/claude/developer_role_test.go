package claude

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRequestOpenAI2ClaudeMessageMapsDeveloperRoleToSystemInsteadOfMessages(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := dto.GeneralOpenAIRequest{
		Model: "claude-opus-5",
		Messages: []dto.Message{
			{Role: "developer", Content: "Follow strict output rules."},
			{Role: "user", Content: "Say hello."},
		},
	}
	claudeReq, err := RequestOpenAI2ClaudeMessage(c, req)
	require.NoError(t, err)
	require.NotNil(t, claudeReq)

	sys := claudeReq.ParseSystem()
	require.Len(t, sys, 1)
	require.NotNil(t, sys[0].Text)
	require.Equal(t, "Follow strict output rules.", *sys[0].Text)

	require.Len(t, claudeReq.Messages, 1)
	require.Equal(t, "user", claudeReq.Messages[0].Role)
}
