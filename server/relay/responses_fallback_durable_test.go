package relay

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type fakeDurableBillingMarker struct{}

func (fakeDurableBillingMarker) GetPreConsumedQuota() int   { return 100 }
func (fakeDurableBillingMarker) NeedsRefund() bool          { return true }
func (fakeDurableBillingMarker) Reserve(int) error          { return nil }
func (fakeDurableBillingMarker) Settle(int) error           { return nil }
func (fakeDurableBillingMarker) Refund(*gin.Context) error  { return nil }

func TestResponsesFallbackCachesExplicitUnsupportedRouteWithoutTransient503Poisoning(t *testing.T) {
	gin.SetMode(gin.TestMode)
	responsesChatOnlyRoutesMu.Lock()
	clear(responsesChatOnlyRoutes)
	responsesChatOnlyRoutesMu.Unlock()

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := &dto.OpenAIResponsesRequest{Model: "zt-qwen-max"}
	info := &relaycommon.RelayInfo{
		RelayMode:                relayconstant.RelayModeResponses,
		ChannelMeta:              &relaycommon.ChannelMeta{ChannelId: 88, ApiType: appconstant.APITypeOpenAI, UpstreamModelName: "qwen-max"},
		ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{PublicName: "zt-qwen-max", SourceModel: "qwen-max"},
	}

	// Transient 503 must NOT permanently mark the route as Chat-only.
	transient503 := types.NewOpenAIError(errors.New("model_route_unavailable"), types.ErrorCodeDoRequestFailed, http.StatusServiceUnavailable)
	require.False(t, isExplicitResponsesEndpointUnsupported(info, req, http.StatusServiceUnavailable, transient503))
	require.False(t, isResponsesChatOnlyRoute(88, "qwen-max"))

	// Explicit 404/501/400 unsupported endpoint marks the (channel, model) route as Chat-only for subsequent pre-dispatch conversion.
	explicit404 := types.NewOpenAIError(errors.New("404 page not found"), types.ErrorCodeDoRequestFailed, http.StatusNotFound)
	require.True(t, isExplicitResponsesEndpointUnsupported(info, req, http.StatusNotFound, explicit404))
	markResponsesChatOnlyRoute(info.ChannelId, info.UpstreamModelName)
	require.True(t, isResponsesChatOnlyRoute(88, "qwen-max"))
	require.True(t, isResponsesChatOnlyRoute(88, "QWEN-MAX"))
	require.False(t, isResponsesChatOnlyRoute(99, "qwen-max"))

	// Non-durable billing session still allows immediate fallback when nothing has been written.
	info.Billing = fakeDurableBillingMarker{}
	require.True(t, shouldFallbackResponsesToChat(c, info, req, http.StatusNotFound, explicit404))
}

func TestRelayTaskFetchUnknownRelayModeReturnsErrorWithoutPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	require.NotPanics(t, func() {
		taskErr := RelayTaskFetch(c, -999)
		require.NotNil(t, taskErr)
		require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		require.Equal(t, "invalid_relay_mode", taskErr.Code)
	})
}
