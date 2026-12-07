package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIManagedRetry403SupplierQuotaFaultsFailOverWhileAmbiguous403StaysBlocked(t *testing.T) {
	for _, code := range []string{"insufficient_user_quota", "insufficient_quota", "insufficient_balance", "quota_exceeded", "model_not_granted", "key_disabled"} {
		t.Run("retry_"+code, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			relaycommon.SetZTAPIPublicationSnapshot(c, &relaycommon.ZTAPIPublicationSnapshot{AllowedChannelIDs: []int{6, 2}})
			err := types.WithOpenAIError(types.OpenAIError{Type: "new_api_error", Code: code, Message: fmt.Sprintf("supplier fault %s", code)}, http.StatusForbidden)
			require.True(t, shouldRetry(c, err, 1))
		})
	}
	for _, code := range []string{"permission_denied", "safety_refusal"} {
		t.Run("block_"+code, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			relaycommon.SetZTAPIPublicationSnapshot(c, &relaycommon.ZTAPIPublicationSnapshot{AllowedChannelIDs: []int{6, 2}})
			err := types.WithOpenAIError(types.OpenAIError{Type: "forbidden", Code: code, Message: "do not retry"}, http.StatusForbidden)
			require.False(t, shouldRetry(c, err, 1))
		})
	}
}
