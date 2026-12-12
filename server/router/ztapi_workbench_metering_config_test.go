package router

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchJointMeteringConfigBindsMixedModelsToOneWallet(t *testing.T) {
	makePin := func(public, source, mapped string) WorkbenchAcceptanceModel {
		return WorkbenchAcceptanceModel{Model: public, Version: 1, SnapshotID: 9, ChannelID: 2,
			UpstreamOrigin: model.ZTAPIWorkbenchOpusBetaOrigin, CredentialSHA256: common.HashZTAPIKey("fixture channel"),
			Execution: &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "responses",
				SourceModel: source, UpstreamModel: mapped, PriceSourceID: 27, PriceSourceVersion: 1, ReceiptSHA256: common.HashZTAPIKey(source)}}
	}
	gpt := makePin("zt-gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol-hc")
	gpt.Execution.ImageInputs = model.ZTAPIWorkbenchInlineImageInputs
	gpt.Execution.ImageProbeBodySHA256 = common.HashZTAPIKey("fixture GPT image sample")
	gpt.Execution.MaxInputTokensPerImage = 4784
	deepseek := makePin("zt-deepseek-v4-pro", "deepseek-v4-pro", "deepseek-v4-pro")
	deepseekBody := common.HashZTAPIKey("fixture DeepSeek text sample")
	config := workbenchPilotConfig{JointExecution: true, WorkbenchAcceptanceConfig: WorkbenchAcceptanceConfig{
		UserIDs: []int{11}, Models: []WorkbenchAcceptanceModel{gpt, deepseek}, TaskLimitQuota: 50000,
	}, WalletCap: &workbenchFablePilotCap{BatchID: "20a28cef-971e-4874-a663-2e895cdf8085",
		ExpiresAt: time.Now().Add(time.Minute).Unix(), BudgetBasis: "ztapi_wallet", MaxRequests: 2, BudgetNanoU: 300_000_000,
		MeteringBodies: map[string]string{gpt.Model: gpt.Execution.ImageProbeBodySHA256, deepseek.Model: deepseekBody}}}
	policies, err := config.jointWalletPolicies()
	require.NoError(t, err)
	require.Len(t, policies, 2)
	vision, text := policies[gpt.Model], policies[deepseek.Model]
	require.True(t, vision.MeteringSample && vision.MeteringImage)
	require.True(t, text.MeteringSample && !text.MeteringImage)
	require.Equal(t, vision.PolicySHA256, text.PolicySHA256)
	require.Equal(t, vision.BatchID, text.BatchID)
	require.EqualValues(t, 150000, text.BudgetQuota)
	require.Equal(t, "/hub/v1/responses", text.WirePath)
	require.Equal(t, deepseekBody, text.ProbeBodySHA256)
	require.Equal(t, model.ZTAPIProviderDeepSeek, jointWorkbenchProvider(deepseek, text, time.Now()))
	require.Empty(t, jointWorkbenchProvider(deepseek, vision, time.Now()))
	require.Equal(t, model.ZTAPIProviderDeepSeek, jointWorkbenchProvider(deepseek, model.ZTAPIWorkbenchPilotPolicy{}, time.Now()))

	config.AllActiveUsers = true
	_, err = config.jointWalletPolicies()
	require.Error(t, err)
	config.AllActiveUsers = false
	config.WalletCap.BudgetNanoU++
	_, err = config.jointWalletPolicies()
	require.Error(t, err)
	config.WalletCap.BudgetNanoU--
	config.WalletCap.MeteringBodies[gpt.Model] = deepseekBody
	_, err = config.jointWalletPolicies()
	require.Error(t, err)
}
