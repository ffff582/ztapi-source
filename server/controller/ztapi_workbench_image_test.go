package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchImageTaskKeyPolicy(t *testing.T) {
	const now = 1000
	const name = "zt-gpt-image-2.5-flare"
	good := workbenchImageKeyRequest{Status: common.TokenStatusEnabled, ExpiredTime: now + 1800, RemainQuota: 500000, ModelLimitsEnabled: true, ModelLimits: name}
	require.True(t, good.allowed(now, 500000))
	for _, alter := range []func(*workbenchImageKeyRequest){
		func(r *workbenchImageKeyRequest) { r.ExpiredTime = -1 }, func(r *workbenchImageKeyRequest) { r.ExpiredTime = now + workbenchImageMaxTTL + 1 },
		func(r *workbenchImageKeyRequest) { r.RemainQuota++ }, func(r *workbenchImageKeyRequest) { r.UnlimitedQuota = true },
		func(r *workbenchImageKeyRequest) { r.ModelLimitsEnabled = false }, func(r *workbenchImageKeyRequest) { r.ModelLimits += " ,zt-glm-5.3" },
		func(r *workbenchImageKeyRequest) { r.ModelLimits = "gpt-image-2.5-flare-hc" }, func(r *workbenchImageKeyRequest) { r.Group = "auto" },
		func(r *workbenchImageKeyRequest) { r.CrossGroupRetry = true },
	} {
		candidate := good
		alter(&candidate)
		require.False(t, candidate.allowed(now, 500000))
	}
	require.False(t, good.allowed(now, 499999))
	token := model.Token{Name: model.ZTAPIWorkbenchImageKeyPrefix + "sample", WorkbenchOnly: true, CreatedTime: now, ExpiredTime: now + 1800, RemainQuota: 500000, ModelLimitsEnabled: true, ModelLimits: name, Group: "default"}
	require.True(t, token.ValidZTAPIWorkbenchImageTaskScope(now+1))
	token.ModelLimits = "zt-glm-5.3"
	require.False(t, token.ValidZTAPIWorkbenchImageTaskScope(now+1))
}
