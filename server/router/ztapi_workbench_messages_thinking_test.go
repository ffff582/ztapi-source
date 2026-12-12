package router

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchThinkingReserveUsesNativeRoute(t *testing.T) {
	const source, public, channel = model.ZTAPIWorkbenchNativeSonnetSource, model.ZTAPIWorkbenchNativeSonnetModel, model.ZTAPIWorkbenchNativeSonnetChannel
	const balance = 100000
	db := setupZTAPIAuthRouterTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.BalanceLedger{}, &model.ZTAPIRequestSettlement{},
		&model.ZTAPIWorkbenchTask{}, &model.ZTAPIModelConfig{}, &model.ZTAPIModelPriceSource{}, &model.ZTAPIModelPublicationSnapshot{}, &model.ZTAPIHealthState{}))
	t.Cleanup(model.InvalidateZTAPIAliasCache)
	user := model.User{Username: "thinking-reserve", AffCode: "thinking-reserve", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", Quota: balance}
	require.NoError(t, db.Create(&user).Error)
	key := model.Token{UserId: user.Id, Status: common.TokenStatusEnabled, RemainQuota: balance,
		Group: "default", ExpiredTime: time.Now().Add(10 * time.Minute).Unix(), ModelLimitsEnabled: true, ModelLimits: public, WorkbenchOnly: true}
	require.NoError(t, db.Create(&key).Error)
	require.NoError(t, db.Create(&model.Channel{Id: channel, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "reserve-only", Key: "fixture-only", Models: source, Group: "default"}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: source, ChannelId: channel, Enabled: true, Weight: 1}).Error)
	seedWorkbenchRouterPublicModel(t, db, channel, source, public)
	publication, err := model.GetZTAPIRuntimePublication(public)
	require.NoError(t, err)
	wire := fmt.Sprintf(`{"model":%q,"max_tokens":128,"stream":true,"tools":[{"name":"mcp__ztapi_read","input_schema":{"type":"object"}}],`+
		`"messages":[{"role":"user","content":"Read"},{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"fixture"},`+
		`{"type":"redacted_thinking","data":"opaque"},{"type":"tool_use","id":"toolu_1","name":"mcp__ztapi_read","input":{}}]},`+
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"Result"}]}]}`, public)
	reserve := func(upstream, task string) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := common.Marshal(gin.H{"task": task, "request": uuid.NewString(), "model": public,
			"legs": []gin.H{{"stage": "child", "wire": wire}}})
		require.NoError(t, err)
		resp := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(resp)
		c.Request = httptest.NewRequest(http.MethodPost, "/__workbench_budget/messages/reserve", bytes.NewReader(raw))
		c.Request.Header.Set("Content-Type", "application/json")
		pin := model.ZTAPIWorkbenchExecution{Role: "project", SourceModel: source, UpstreamModel: source, ClientProtocol: "messages", UpstreamProtocol: upstream,
			PriceSourceID: publication.PriceSourceID, PriceSourceVersion: publication.PriceSourceVersion, PinnedChannelID: channel}
		c.Request = c.Request.WithContext(model.WithZTAPIWorkbenchExecution(c.Request.Context(), pin))
		c.Set("id", user.Id)
		c.Set("token_id", key.Id)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		defer common.CleanupBodyStorage(c)
		controller.ReserveZTAPIWorkbenchMessages(balance)(c)
		c.Writer.WriteHeaderNow()
		return resp
	}
	response := reserve("chat-completions", uuid.NewString())
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	var count int64
	require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&key, key.Id).Error)
	require.EqualValues(t, balance, user.Quota)
	require.EqualValues(t, balance, key.RemainQuota)
	task := uuid.NewString()
	response = reserve("messages", task)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var hold model.ZTAPIRequestSettlement
	require.NoError(t, db.Where("workbench_task_id = ?", task).Take(&hold).Error)
	require.Equal(t, common.HashZTAPIKey(wire), hold.WorkbenchBodySHA256)
	require.Equal(t, 128, hold.WorkbenchOutputMax)
	require.Equal(t, min(service.ZTAPIWorkbenchMaxWire, 2*len(wire)+512), hold.WorkbenchOutboundMax)
	require.Equal(t, model.ZTAPISettlementReserved, hold.Status)
	require.False(t, hold.Dispatched)
}
