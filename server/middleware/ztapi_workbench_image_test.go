package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchImageTaskRouteScope(t *testing.T) {
	now := common.GetTimestamp()
	token := &model.Token{Name: model.ZTAPIWorkbenchImageKeyPrefix + "fixture", WorkbenchOnly: true, CreatedTime: now - 1, ExpiredTime: now + 100,
		RemainQuota: 500000, Group: "default", ModelLimitsEnabled: true, ModelLimits: "zt-gpt-image-2.5-sunburst"}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	for _, path := range []string{"/v1/images/generations", "/v1/images/edits", "/v1/images/variations", "/v1/chat/completions", "/v1/v1/images/generations"} {
		c.Request = httptest.NewRequest(http.MethodPost, path, nil)
		require.Equal(t, path == "/v1/images/generations" || path == "/v1/images/edits", allowZTAPIWorkbenchImageTask(c, token), path)
	}
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/images/generations", nil)
	require.False(t, allowZTAPIWorkbenchImageTask(c, token))
	c.Request.Method = http.MethodPost
	token.WorkbenchOnly = false
	require.False(t, allowZTAPIWorkbenchImageTask(c, token))
}
