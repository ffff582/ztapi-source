package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchM2PublicationFollowsRepriceWithStaleAliasCache(t *testing.T) {
	initializeRouterRelayTestColumnNames(t)
	db := setupZTAPIAuthRouterTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.ZTAPIModelConfig{},
		&model.ZTAPIModelPriceSource{}, &model.ZTAPIModelPublicationSnapshot{}, &model.ZTAPIHealthState{}, &model.ZTAPIRequestSettlement{}, &model.ZTAPIWorkbenchTask{}))
	t.Cleanup(model.InvalidateZTAPIAliasCache)
	const public, source, channel, key = "zt-gpt-6.1-sol", "gpt-6.1-sol", 2, "synthetic-credential"
	origin := model.ZTAPIWorkbenchOpusBetaOrigin
	mapping := `{"gpt-6.1-sol":"gpt-6.1-sol-hc"}`
	require.NoError(t, db.Create(&model.Channel{Id: channel, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
		Key: key, BaseURL: &origin, Group: "default", Models: source, ModelMapping: &mapping}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: source, ChannelId: channel, Enabled: true}).Error)
	seedWorkbenchRouterPublicModel(t, db, channel, source, public)
	before, err := model.GetZTAPIRuntimePublication(public)
	require.NoError(t, err)
	pin := WorkbenchAcceptanceModel{Model: public, ChannelID: channel, UpstreamOrigin: origin, CredentialSHA256: common.HashZTAPIKey(key),
		Version: before.Version, SnapshotID: before.SnapshotID, Execution: &model.ZTAPIWorkbenchExecution{
			Role: "project", ClientProtocol: "responses", UpstreamProtocol: "responses", SourceModel: source, UpstreamModel: "gpt-6.1-sol-hc",
			PriceSourceID: before.PriceSourceID, PriceSourceVersion: before.PriceSourceVersion,
			ReceiptSHA256: common.HashZTAPIKey("text fixture"), ImageReceiptSHA256: common.HashZTAPIKey("vision fixture"),
			ImageInputs: model.ZTAPIWorkbenchInlineImageInputs, MaxInputTokensPerImage: 4784,
		}}
	p := workbenchAcceptancePolicy{allActiveUsers: true, jointExecution: true, models: map[string]WorkbenchAcceptanceModel{public: pin}}
	ctx := func() *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
		return c
	}
	previous := p.usableModelSnapshot(ctx(), public, "default", nil)
	require.NotNil(t, previous)
	require.Equal(t, before.SnapshotID, previous.WorkbenchSnapshotID)
	visual := *before
	visual.Modality = "multimodal"
	safe := p.usableModelSnapshot(ctx(), public, "default", map[string]model.ZTAPIRuntimePublication{public: visual})
	require.Equal(t, model.ZTAPIModalityText, safe.Modality, "visual chat keeps its token settlement path")
	visual.MediaPriceContractJSON = `{"image":"generated-media"}`
	require.Nil(t, p.jointAuthorizedPublication(ctx(), pin, "default", map[string]model.ZTAPIRuntimePublication{public: visual}))
	visual.Modality, visual.MediaPriceContractJSON = model.ZTAPIModalityImage, ""
	require.Nil(t, p.jointAuthorizedPublication(ctx(), pin, "default", map[string]model.ZTAPIRuntimePublication{public: visual}))
	frozen, err := common.Marshal(previous)
	require.NoError(t, err)
	const task, hold = "10000000-0000-4000-a000-000000000000", "20000000-0000-4000-a000-000000000000"
	require.NoError(t, db.Create(&model.ZTAPIWorkbenchTask{ID: task, UserID: 41, Model: public, LimitQuota: 500}).Error)
	row := model.ZTAPIRequestSettlement{OperationID: hold, RequestID: hold, WorkbenchTaskID: task, WorkbenchBatchID: hold, WorkbenchStage: "main",
		PublicModel: public, UserID: 41, TokenID: 52, WorkbenchOutboundMax: 512, WorkbenchOutputMax: 100,
		Status: model.ZTAPISettlementReserved, ReservedQuota: 500, TokenReservedQuota: 500, PriceSnapshotJSON: string(frozen),
		UsageJSON: "{}", ChargeDimensionsJSON: "[]", MissingDimensionsJSON: "[]"}
	require.NoError(t, db.Create(&row).Error)
	var price model.ZTAPIModelPriceSource
	var snapshot model.ZTAPIModelPublicationSnapshot
	require.NoError(t, db.First(&price, before.PriceSourceID).Error)
	require.NoError(t, db.First(&snapshot, before.SnapshotID).Error)
	price.ID, price.Version = 0, price.Version+1
	require.NoError(t, db.Create(&price).Error)
	snapshot.ID, snapshot.ModelVersion, snapshot.PriceSourceID = 0, snapshot.ModelVersion+1, price.ID
	require.NoError(t, db.Create(&snapshot).Error)
	require.NoError(t, db.Model(&model.ZTAPIModelConfig{}).Where("id = ?", before.ModelConfigID).
		Updates(map[string]any{"version": snapshot.ModelVersion, "publication_snapshot_id": snapshot.ID}).Error)
	// Leave the existing alias cache warm: the production lookup must observe
	// the current publication even if an independent pricing process wrote it.
	latest := p.usableModelSnapshot(ctx(), public, "default", nil)
	require.NotNil(t, latest)
	require.Equal(t, snapshot.ID, latest.WorkbenchSnapshotID)
	require.Equal(t, snapshot.ModelVersion, latest.Version)
	require.Equal(t, price.ID, latest.PriceSourceID)
	require.Equal(t, price.Version, latest.PriceSourceVersion)
	c := ctx()
	c.Request.Header.Set("X-ZTAPI-Task", task)
	c.Request.Header.Set("X-ZTAPI-Hold", hold)
	owner := &model.Token{Id: 52, UserId: 41}
	bound, status := workbenchOwnedFrozenPrice(c, owner, pin, latest, false)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, previous, bound, "the existing owned hold must not be silently repriced")
	stored, err := common.Marshal(bound)
	require.NoError(t, err)
	require.Equal(t, frozen, stored)
	_, status = workbenchOwnedFrozenPrice(c, &model.Token{Id: 53, UserId: 41}, pin, latest, false)
	require.Equal(t, http.StatusConflict, status)
	_, status = workbenchOwnedFrozenPrice(c, owner, pin, latest, true)
	require.Equal(t, http.StatusConflict, status)
	require.NoError(t, db.Model(&model.ZTAPIWorkbenchTask{}).Where("id = ?", task).Update("pilot_batch_id", "closed-probe").Error)
	_, status = workbenchOwnedFrozenPrice(c, owner, pin, latest, false)
	require.Equal(t, http.StatusConflict, status)
	c.Request.Header.Add("X-ZTAPI-Hold", hold)
	_, status = workbenchOwnedFrozenPrice(c, owner, pin, latest, false)
	require.Equal(t, http.StatusBadRequest, status)
	p.allActiveUsers = false
	require.False(t, p.usableModel(ctx(), public, "default"), "allowlisted policies still require exact pins")
	p.allActiveUsers = true
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", channel).Update("key", "rotated-unapproved").Error)
	require.False(t, p.usableModel(ctx(), public, "default"), "revision changes do not relax credential checks")
}
