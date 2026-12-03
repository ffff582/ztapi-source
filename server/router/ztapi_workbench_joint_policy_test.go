package router

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchJointAdmission(t *testing.T) {
	initializeRouterRelayTestColumnNames(t)
	db := setupZTAPIAuthRouterTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.ZTAPIModelConfig{},
		&model.ZTAPIModelPriceSource{}, &model.ZTAPIModelPublicationSnapshot{}, &model.ZTAPIHealthState{}))
	t.Cleanup(model.InvalidateZTAPIAliasCache)
	seedZTAPIRouterUser(t, "joint-owner", "synthetic-password")
	seedZTAPIRouterUser(t, "joint-other", "synthetic-password")
	var owner, other model.User
	require.NoError(t, db.Where("username = ?", "joint-owner").Take(&owner).Error)
	require.NoError(t, db.Where("username = ?", "joint-other").Take(&other).Error)
	require.NoError(t, db.Model(&owner).Updates(map[string]any{"group": "default", "quota": 5000}).Error)
	const alias = "zt-gpt-5.5"
	const source = "gpt-5.5"
	const channelID = 42
	origin, credential := "http://127.0.0.1:1", "fixture-channel-key"
	channel := model.Channel{Id: channelID, Type: constant.ChannelTypeOpenAI, Key: credential,
		BaseURL: &origin, Group: "default", Models: source, Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: source, ChannelId: channelID, Enabled: true}).Error)
	backup := channel
	backup.Id = 43
	require.NoError(t, db.Create(&backup).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: source, ChannelId: backup.Id, Enabled: true}).Error)
	const saleOnly = "zt-gpt-4.1"
	seedWorkbenchRouterPublicModel(t, db, channelID, "gpt-4.1", saleOnly)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-4.1", ChannelId: channelID, Enabled: true}).Error)
	seedWorkbenchRouterPublicModel(t, db, channelID, source, alias, backup.Id)
	pub, err := model.GetZTAPIRuntimePublication(alias)
	require.NoError(t, err)
	pin := WorkbenchAcceptanceModel{Model: alias, Version: pub.Version, SnapshotID: pub.SnapshotID,
		ChannelID: channelID, UpstreamOrigin: origin, CredentialSHA256: common.HashZTAPIKey(credential),
		Execution: &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses",
			UpstreamProtocol: "responses", SourceModel: source, UpstreamModel: source,
			PriceSourceID: pub.PriceSourceID, PriceSourceVersion: pub.PriceSourceVersion,
			ReceiptSHA256: common.HashZTAPIKey("synthetic accounting evidence")}}
	p, err := newWorkbenchPolicy(WorkbenchAcceptanceConfig{
		TaskLimitQuota: 5000, UserIDs: []int{owner.Id, other.Id}, Models: []WorkbenchAcceptanceModel{pin},
	}, false, true)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/workbench/models", nil)
	c.Set("id", owner.Id)
	p.accountCatalog(false, true, false)(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `["zt-gpt-5.5"]`, string(mustWorkbenchCatalogField(t, rec, "data")))
	require.Contains(t, rec.Body.String(), `"contract":"ztapi-workbench-responses-v1"`)
	require.Contains(t, rec.Body.String(), `"role":"project"`)
	require.NotContains(t, rec.Body.String(), `"image_inputs"`)
	require.Contains(t, string(mustWorkbenchCatalogField(t, rec, "market")), saleOnly)
	require.NotContains(t, rec.Body.String(), pin.CredentialSHA256)
	require.NotContains(t, rec.Body.String(), pin.Execution.ReceiptSHA256)
	require.False(t, p.usableModel(c, saleOnly, "default"))
	require.False(t, p.usableModel(c, alias, "auto"))
	unverifiedImages := *pin.Execution
	unverifiedImages.ImageInputs = model.ZTAPIWorkbenchInlineImageInputs
	unverifiedPin := pin
	unverifiedPin.Execution = &unverifiedImages
	require.False(t, validJointWorkbenchPin(unverifiedPin))
	t.Run("verified native image pin", func(t *testing.T) {
		verified := unverifiedImages
		verified.MaxInputTokensPerImage = 2048
		verified.ImageReceiptSHA256 = common.HashZTAPIKey("synthetic image accounting evidence")
		imagePin := pin
		imagePin.Execution = &verified
		require.True(t, validJointWorkbenchPin(imagePin))
		p.models[alias] = imagePin
		t.Cleanup(func() { p.models[alias] = pin })
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/workbench/models", nil)
		ctx.Set("id", owner.Id)
		p.accountCatalog(false, true, false)(ctx)
		require.Contains(t, w.Body.String(), `"image_inputs":"inline-base64-v1"`)
		require.NotContains(t, w.Body.String(), verified.ImageReceiptSHA256)
		require.EqualValues(t, 196608, workbenchRequestBodyLimit(ctx))
		ctx.Request = ctx.Request.WithContext(model.WithZTAPIWorkbenchExecution(ctx.Request.Context(), verified))
		require.Greater(t, workbenchRequestBodyLimit(ctx), int64(196608))
		checkWorkbenchJointImageReserve(t, db, p, pin, owner.Id)
	})

	key := model.Token{UserId: owner.Id, KeyHash: common.HashZTAPIKey("fixture-task-token"), WorkbenchOnly: true, Status: common.TokenStatusEnabled,
		RemainQuota: 5000, ModelLimitsEnabled: true, ModelLimits: alias, ExpiredTime: time.Now().Add(10 * time.Minute).Unix()}
	require.NoError(t, db.Create(&key).Error)
	engine := gin.New()
	for _, path := range []string{"/__workbench_budget/reserve", "/__workbench_budget/messages/reserve", "/__workbench_budget/release"} {
		engine.POST(path, func(c *gin.Context) {
			c.Set("id", owner.Id)
			if c.GetHeader("fixture-other-owner") != "" {
				c.Set("id", other.Id)
			}
			c.Set("token_id", key.Id)
		}, p.dispatchGate, func(c *gin.Context) { c.Status(http.StatusNoContent) })
	}
	request := func(path string, crossOwner bool) int {
		r := httptest.NewRequest(http.MethodPost, "/__workbench_budget"+path, nil)
		if crossOwner {
			r.Header.Set("fixture-other-owner", "yes")
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w.Code
	}
	require.Equal(t, http.StatusNoContent, request("/reserve", false))
	require.Equal(t, http.StatusForbidden, request("/messages/reserve", false))
	require.Equal(t, http.StatusForbidden, request("/reserve", true))
	require.Equal(t, http.StatusForbidden, request("/release", true))

	for _, drift := range []struct {
		name string
		col  string
		bad  any
		good any
	}{
		{"credentials", "key", "rotated", credential},
		{"origin", "base_url", "http://127.0.0.1:2", origin},
		{"disabled", "status", common.ChannelStatusManuallyDisabled, common.ChannelStatusEnabled},
		{"mapping", "model_mapping", `{"gpt-5.5":"another-model"}`, nil},
		{"header-override", "header_override", `{"Authorization":"alternate"}`, nil},
	} {
		t.Run(drift.name, func(t *testing.T) {
			require.NoError(t, db.Model(&channel).Update(drift.col, drift.bad).Error)
			t.Cleanup(func() { require.NoError(t, db.Model(&channel).Update(drift.col, drift.good).Error) })
			require.Equal(t, http.StatusForbidden, request("/reserve", false))
			require.Equal(t, http.StatusNoContent, request("/release", false))
		})
	}
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ? AND model = ?", channelID, source).Update("enabled", false).Error)
	require.Equal(t, http.StatusForbidden, request("/reserve", false))
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ? AND model = ?", channelID, source).Update("enabled", true).Error)
	t.Run("stale cached price version", func(t *testing.T) {
		source := db.Table("ztapi_model_price_sources").Where("id = ?", pub.PriceSourceID)
		require.NoError(t, source.Update("version", pub.PriceSourceVersion+1).Error)
		t.Cleanup(func() { require.NoError(t, source.Update("version", pub.PriceSourceVersion).Error) })
		require.Equal(t, http.StatusForbidden, request("/reserve", false))
	})
	// The public publication cache is deliberately not invalidated.
	require.NoError(t, db.Model(&model.ZTAPIModelConfig{}).Where("id = ?", pub.ModelConfigID).Update("published", false).Error)
	require.Equal(t, http.StatusForbidden, request("/reserve", false))
}

func mustWorkbenchCatalogField(t *testing.T, rec *httptest.ResponseRecorder, field string) []byte {
	t.Helper()
	var result map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
	data, err := common.Marshal(result[field])
	require.NoError(t, err)
	return data
}

func TestWorkbenchJointKimiResponsesPin(t *testing.T) {
	pin := WorkbenchAcceptanceModel{Model: "zt-kimi-k2.7-code", ChannelID: 2,
		UpstreamOrigin: "https://ai.yunxinapi.com/hub", CredentialSHA256: common.HashZTAPIKey("fixture key"),
		Execution: &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "chat-completions",
			SourceModel: "kimi-k2.7-code", UpstreamModel: "kimi-k2.7-code", PriceSourceID: 1, PriceSourceVersion: 1,
			ReceiptSHA256: common.HashZTAPIKey("fixture receipt")}}
	require.True(t, validJointWorkbenchPin(pin))
	for _, tc := range []struct {
		name   string
		mutate func(*WorkbenchAcceptanceModel)
	}{
		{"channel", func(p *WorkbenchAcceptanceModel) { p.ChannelID = 8 }},
		{"origin", func(p *WorkbenchAcceptanceModel) { p.UpstreamOrigin = "https://other.invalid/hub" }},
		{"mapping", func(p *WorkbenchAcceptanceModel) { p.Execution.UpstreamModel = "kimi-k2.7-code-other" }},
		{"alias", func(p *WorkbenchAcceptanceModel) { p.Model = "zt-kimi-k2.6" }},
		{"native protocol", func(p *WorkbenchAcceptanceModel) { p.Execution.UpstreamProtocol = "responses" }},
		{"missing evidence", func(p *WorkbenchAcceptanceModel) { p.Execution.ReceiptSHA256 = "" }},
		{"images", func(p *WorkbenchAcceptanceModel) {
			p.Execution.ImageInputs, p.Execution.MaxInputTokensPerImage = "inline-base64-v1", 4096
			p.Execution.ImageReceiptSHA256 = common.HashZTAPIKey("fixture image receipt")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, e := pin, *pin.Execution
			p.Execution = &e
			tc.mutate(&p)
			require.False(t, validJointWorkbenchPin(p))
		})
	}
}

func TestWorkbenchJointAdmitsOnlyPinnedNativeSonnetMessages(t *testing.T) {
	pin := WorkbenchAcceptanceModel{Model: "zt-claude-sonnet-5.5", ChannelID: 4,
		UpstreamOrigin: "https://route.invalid", CredentialSHA256: common.HashZTAPIKey("fixture credential"),
		Execution: &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "messages", UpstreamProtocol: "messages",
			SourceModel: "claude-sonnet-5-5", UpstreamModel: "claude-sonnet-5-5", PriceSourceID: 1906, PriceSourceVersion: 3,
			ReceiptSHA256: common.HashZTAPIKey("fixture text accounting")}}
	require.True(t, validJointWorkbenchPin(pin))
	withImages := *pin.Execution
	withImages.ImageInputs = model.ZTAPIWorkbenchInlineImageInputs
	withImages.MaxInputTokensPerImage = 4784
	pin.Execution = &withImages
	require.False(t, validJointWorkbenchPin(pin))
	withImages.ImageReceiptSHA256 = withImages.ReceiptSHA256
	require.False(t, validJointWorkbenchPin(pin))
	withImages.ImageReceiptSHA256 = common.HashZTAPIKey("fixture image accounting")
	require.True(t, validJointWorkbenchPin(pin))
	for name, alter := range map[string]func(*WorkbenchAcceptanceModel){
		"wrong channel":     func(p *WorkbenchAcceptanceModel) { p.ChannelID = 2 },
		"wrong model":       func(p *WorkbenchAcceptanceModel) { p.Model = "zt-claude-sonnet-5" },
		"mapped upstream":   func(p *WorkbenchAcceptanceModel) { p.Execution.UpstreamModel = "claude-sonnet-5-5-alt" },
		"chat conversion":   func(p *WorkbenchAcceptanceModel) { p.Execution.UpstreamProtocol = "chat-completions" },
		"unexpected prefix": func(p *WorkbenchAcceptanceModel) { p.UpstreamOrigin += "/hub" },
	} {
		t.Run(name, func(t *testing.T) {
			candidate, execution := pin, *pin.Execution
			candidate.Execution = &execution
			alter(&candidate)
			require.False(t, validJointWorkbenchPin(candidate))
		})
	}
}

func TestWorkbenchJointPlatformWhitelist(t *testing.T) {
	makePin := func(id, source, upstream, client, supplier, origin string, channel int) WorkbenchAcceptanceModel {
		return WorkbenchAcceptanceModel{Model: id, ChannelID: channel, UpstreamOrigin: origin,
			SnapshotID: 1, Version: 1, CredentialSHA256: common.HashZTAPIKey("synthetic credential"),
			Execution: &model.ZTAPIWorkbenchExecution{Role: "project", SourceModel: source, UpstreamModel: upstream,
				ClientProtocol: client, UpstreamProtocol: supplier, PriceSourceID: 1, PriceSourceVersion: 1,
				ReceiptSHA256: common.HashZTAPIKey("synthetic provider receipt")}}
	}
	opus := makePin(model.ZTAPIWorkbenchOpusBetaModel, model.ZTAPIWorkbenchOpusBetaSource, model.ZTAPIWorkbenchOpusBetaMapping,
		"messages", "chat-completions", model.ZTAPIWorkbenchOpusBetaOrigin, 2)
	sonnet := makePin(model.ZTAPIWorkbenchNativeSonnetModel, model.ZTAPIWorkbenchNativeSonnetSource, model.ZTAPIWorkbenchNativeSonnetSource,
		"messages", "messages", "https://supplier.invalid", 4)
	deepseek := makePin("zt-deepseek-v4-pro", "deepseek-v4-pro", "deepseek-v4-pro",
		"responses", "responses", model.ZTAPIWorkbenchOpusBetaOrigin, 2)
	gpt := makePin("zt-gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol-hc", "responses", "responses", model.ZTAPIWorkbenchOpusBetaOrigin, 2)
	gpt.Execution.ImageInputs, gpt.Execution.MaxInputTokensPerImage = model.ZTAPIWorkbenchInlineImageInputs, 4784
	gpt.Execution.ImageReceiptSHA256 = common.HashZTAPIKey("synthetic image usage")
	require.True(t, validJointPlatformModels([]WorkbenchAcceptanceModel{opus, gpt, deepseek}))
	require.True(t, validJointPlatformModels([]WorkbenchAcceptanceModel{deepseek, opus, gpt}))
	require.False(t, validJointPlatformModels([]WorkbenchAcceptanceModel{opus, sonnet, gpt}))
	require.True(t, validJointPlatformModels([]WorkbenchAcceptanceModel{opus, gpt}))
	require.True(t, validJointPlatformModels([]WorkbenchAcceptanceModel{gpt, opus}))
	require.False(t, validJointPlatformModels([]WorkbenchAcceptanceModel{deepseek, gpt}))
	require.False(t, validJointPlatformModels([]WorkbenchAcceptanceModel{deepseek, opus}))
	require.False(t, validJointPlatformModels([]WorkbenchAcceptanceModel{opus, gpt, deepseek, sonnet}))
	require.False(t, validJointPlatformModels([]WorkbenchAcceptanceModel{opus, gpt, gpt}))
	require.False(t, validJointPlatformModels([]WorkbenchAcceptanceModel{gpt, gpt}))
	require.Equal(t, model.ZTAPIProviderDeepSeek, jointWorkbenchProvider(deepseek, model.ZTAPIWorkbenchPilotPolicy{}, time.Now()))
	for _, alter := range []func(*WorkbenchAcceptanceModel){
		func(p *WorkbenchAcceptanceModel) { p.ChannelID = 8 },
		func(p *WorkbenchAcceptanceModel) { p.UpstreamOrigin = "https://supplier.invalid/hub" },
		func(p *WorkbenchAcceptanceModel) { p.Execution.UpstreamModel = "deepseek-v4.1-flash" },
		func(p *WorkbenchAcceptanceModel) {
			p.Execution.ImageInputs, p.Execution.MaxInputTokensPerImage = model.ZTAPIWorkbenchInlineImageInputs, 4784
			p.Execution.ImageReceiptSHA256 = common.HashZTAPIKey("not a DeepSeek image authorization")
		},
	} {
		changed, execution := deepseek, *deepseek.Execution
		changed.Execution = &execution
		alter(&changed)
		require.False(t, validJointPlatformModels([]WorkbenchAcceptanceModel{opus, gpt, changed}))
		require.Empty(t, jointWorkbenchProvider(changed, model.ZTAPIWorkbenchPilotPolicy{}, time.Now()))
	}
	config := workbenchPilotConfig{JointExecution: true, WorkbenchAcceptanceConfig: WorkbenchAcceptanceConfig{
		UserIDs: []int{10}, Models: []WorkbenchAcceptanceModel{gpt, deepseek}, TaskLimitQuota: 250000,
	}, WalletCap: &workbenchFablePilotCap{BatchID: "20a28cef-971e-4874-a663-2e895cdf8085",
		ExpiresAt: time.Now().Add(time.Minute).Unix(), BudgetBasis: "ztapi_wallet", MaxRequests: 8, BudgetNanoU: 500_000_000}}
	policies, err := config.jointWalletPolicies()
	require.NoError(t, err)
	require.Len(t, policies, 2)
	require.Equal(t, policies[gpt.Model].PolicySHA256, policies[deepseek.Model].PolicySHA256)
	require.EqualValues(t, 250000, policies[deepseek.Model].BudgetQuota)
	require.Equal(t, "/hub/v1/responses", policies[deepseek.Model].WirePath)
	gpt.Execution.ImageReceiptSHA256 = ""
	gpt.Execution.ImageProbeBodySHA256 = common.HashZTAPIKey("synthetic exact probe-only body")
	require.False(t, validJointPlatformModels([]WorkbenchAcceptanceModel{opus, gpt}))
}

func TestWorkbenchJointSingleGPTImageProbe(t *testing.T) {
	gpt := WorkbenchAcceptanceModel{Model: "zt-gpt-6.1-sol", ChannelID: 2, UpstreamOrigin: model.ZTAPIWorkbenchOpusBetaOrigin,
		SnapshotID: 1621, Version: 6, CredentialSHA256: common.HashZTAPIKey("synthetic credential"),
		Execution: &model.ZTAPIWorkbenchExecution{Role: "project", SourceModel: "gpt-6.1-sol", UpstreamModel: "gpt-6.1-sol-hc",
			ClientProtocol: "responses", UpstreamProtocol: "responses", PriceSourceID: 1, PriceSourceVersion: 1,
			ReceiptSHA256: common.HashZTAPIKey("synthetic provider receipt"), ImageInputs: model.ZTAPIWorkbenchInlineImageInputs,
			MaxInputTokensPerImage: 4784, ImageProbeBodySHA256: common.HashZTAPIKey("synthetic single image body")}}
	config := workbenchPilotConfig{JointExecution: true, WorkbenchAcceptanceConfig: WorkbenchAcceptanceConfig{
		UserIDs: []int{10}, Models: []WorkbenchAcceptanceModel{gpt}, TaskLimitQuota: 50000,
	}, WalletCap: &workbenchFablePilotCap{BatchID: "20a28cef-971e-4874-a663-2e895cdf8085",
		ExpiresAt: time.Now().Add(time.Minute).Unix(), BudgetBasis: "ztapi_wallet", MaxRequests: 1, BudgetNanoU: 100_000_000}}
	policies, err := config.jointWalletPolicies()
	require.NoError(t, err)
	require.Len(t, policies, 1)
	policy := policies[gpt.Model]
	require.Equal(t, 1, policy.MaxRequests)
	require.EqualValues(t, 50000, policy.BudgetQuota)
	require.Equal(t, gpt.Execution.ImageProbeBodySHA256, policy.ProbeBodySHA256)
	require.False(t, validJointPlatformModels(config.Models))
	config.WalletCap.MaxRequests = 2
	_, err = config.jointWalletPolicies()
	require.Error(t, err)
	config.WalletCap.MaxRequests = 1
	config.WalletCap.BudgetNanoU++
	_, err = config.jointWalletPolicies()
	require.Error(t, err)
	config.WalletCap.BudgetNanoU--
	sonnet, execution := gpt, *gpt.Execution
	sonnet.Model, sonnet.ChannelID, sonnet.UpstreamOrigin = model.ZTAPIWorkbenchNativeSonnetModel, model.ZTAPIWorkbenchNativeSonnetChannel, "https://supplier.invalid"
	execution.ClientProtocol, execution.UpstreamProtocol = "messages", "messages"
	execution.SourceModel, execution.UpstreamModel = model.ZTAPIWorkbenchNativeSonnetSource, model.ZTAPIWorkbenchNativeSonnetSource
	sonnet.Execution = &execution
	require.True(t, validJointWorkbenchPin(sonnet))
	config.Models = []WorkbenchAcceptanceModel{sonnet}
	_, err = config.jointWalletPolicies()
	require.Error(t, err)
}

func TestWorkbenchJointSingleGPTCloseoutWallet(t *testing.T) {
	gpt := WorkbenchAcceptanceModel{Model: "zt-gpt-6.1-sol", ChannelID: 2, UpstreamOrigin: model.ZTAPIWorkbenchOpusBetaOrigin,
		SnapshotID: 1621, Version: 6, CredentialSHA256: common.HashZTAPIKey("synthetic credential"),
		Execution: &model.ZTAPIWorkbenchExecution{Role: "project", SourceModel: "gpt-6.1-sol", UpstreamModel: "gpt-6.1-sol-hc",
			ClientProtocol: "responses", UpstreamProtocol: "responses", PriceSourceID: 1, PriceSourceVersion: 1,
			ReceiptSHA256: common.HashZTAPIKey("synthetic provider receipt"), ImageInputs: model.ZTAPIWorkbenchInlineImageInputs,
			MaxInputTokensPerImage: 4784, ImageReceiptSHA256: common.HashZTAPIKey("synthetic verified image receipt")}}
	config := workbenchPilotConfig{JointExecution: true, WorkbenchAcceptanceConfig: WorkbenchAcceptanceConfig{
		UserIDs: []int{10}, Models: []WorkbenchAcceptanceModel{gpt}, TaskLimitQuota: 100000,
	}, WalletCap: &workbenchFablePilotCap{BatchID: "20a28cef-971e-4874-a663-2e895cdf8085",
		ExpiresAt: time.Now().Add(time.Minute).Unix(), BudgetBasis: "ztapi_wallet", MaxRequests: 12, BudgetNanoU: 200_000_000}}
	policies, err := config.jointWalletPolicies()
	require.NoError(t, err)
	require.Len(t, policies, 1)
	policy := policies[gpt.Model]
	require.Equal(t, 12, policy.MaxRequests)
	require.EqualValues(t, 100000, policy.BudgetQuota)
	require.Equal(t, "/hub/v1/responses", policy.WirePath)
	require.Empty(t, policy.ProbeBodySHA256)
	require.False(t, validJointPlatformModels(config.Models))
}

func TestWorkbenchManifestNegotiatesProvisionalOnlyWithDispatch(t *testing.T) {
	for _, tt := range []struct {
		name   string
		config workbenchPilotConfig
		want   bool
	}{
		{"dispatch", workbenchPilotConfig{DispatchEnabled: true}, true},
		{"read-only", workbenchPilotConfig{ReadOnly: true}, false},
		{"drain", workbenchPilotConfig{DrainOnly: true}, false},
		{"joint-market-only", workbenchPilotConfig{JointExecution: true, DispatchEnabled: true}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			engine := gin.New()
			p := workbenchAcceptancePolicy{jointExecution: tt.config.JointExecution}
			mountWorkbenchFirstPartyPilot(engine, tt.config, p, model.ZTAPIWorkbenchPilotPolicy{})
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/ztapi-workbench", nil))
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
			if tt.want {
				require.Equal(t, `"provisional-v1"`, string(mustWorkbenchCatalogField(t, rec, "stream")))
			} else {
				require.NotContains(t, rec.Body.String(), `"stream"`)
			}
		})
	}
}
