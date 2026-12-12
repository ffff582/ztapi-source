package router

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRC41CParentBudgetCrossModelCrossProtocolAndOverrun(t *testing.T) {
	t.Setenv(workbenchPilotConfigEnv, "")
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_HOSTED_SEARCH_ENABLED", "0")
	translate := common.TranslateMessage
	require.NoError(t, i18n.Init())
	t.Cleanup(func() { common.TranslateMessage = translate })
	initializeRouterRelayTestColumnNames(t)
	db := setupZTAPIAuthRouterTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.Ability{}, &model.BalanceLedger{}, &model.BillingRefundPending{},
		&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementFinalizationIntent{},
		&model.ZTAPIWorkbenchTask{}, &model.ZTAPIWorkbenchParentBudget{}, &model.ZTAPIWorkbenchParentTaskLink{},
		&model.ZTAPIModelConfig{}, &model.ZTAPIModelPriceSource{},
		&model.ZTAPIModelPublicationSnapshot{}, &model.ZTAPIHealthState{},
	))
	require.NoError(t, model.MigrateZTAPISupplierRefund(db))
	require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
	require.NoError(t, model.MigrateZTAPISettlementLogOutbox(db))
	require.NoError(t, model.MigrateLogDBZTAPISettlementLogs(db))
	require.NoError(t, model.MigrateZTAPIFinanceAlerts(db))

	oldRate, oldBatch, oldQuota := setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit
	setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = false, false, 500000
	t.Cleanup(func() {
		setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = oldRate, oldBatch, oldQuota
		model.InvalidateZTAPIAliasCache()
	})
	ratio_setting.InitRatioSettings()
	service.InitTokenEncoders()

	const (
		planSource = "gpt-5.5"
		planPublic = "zt-gpt-5.5"
		planChanID = 47

		codeSource = "claude-sonnet-5"
		codePublic = "zt-claude-sonnet-5"
		codeChanID = 49

		auxSource = "gpt-4.1-mini"
		auxPublic = "zt-gpt-4.1-mini"
		auxChanID = 51
	)

	var responsesHits atomic.Int32
	var messagesHits atomic.Int32
	var overrunTokens atomic.Int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-ZTAPI-Session") != "" {
			t.Errorf("X-ZTAPI-Session leaked to upstream: %q", r.Header.Get("X-ZTAPI-Session"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var body struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(rawBody, &body)
		w.Header().Set("Content-Type", "text/event-stream")

		if r.URL.Path == "/v1/messages" || r.URL.Path == "/v1/chat/completions" || r.URL.Path == "/hub/v1/chat/completions" {
			hit := messagesHits.Add(1)
			id := fmt.Sprintf("msg_rc41c_%d", hit)
			w.Header().Set("X-Request-ID", id)
			w.WriteHeader(http.StatusOK)
			if strings.HasSuffix(r.URL.Path, "/chat/completions") {
				_, _ = fmt.Fprintf(w, "data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"coded\"}}]}\n\n", id, codeSource)
				_, _ = fmt.Fprintf(w, "data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n", id, codeSource)
				_, _ = fmt.Fprintf(w, "data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[],\"usage\":{\"prompt_tokens\":40,\"completion_tokens\":20,\"total_tokens\":60,\"prompt_tokens_details\":{\"cached_tokens\":10}}}\n\ndata: [DONE]\n\n", id, codeSource)
			} else {
				_, _ = fmt.Fprintf(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"id\":%q,\"role\":\"assistant\",\"model\":%q,\"content\":[],\"usage\":{\"input_tokens\":40,\"output_tokens\":0}}}\n\n", id, body.Model)
				_, _ = io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"coded\"}}\n\nevent: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":20}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			}
			w.(http.Flusher).Flush()
			return
		}

		hit := responsesHits.Add(1)
		id := fmt.Sprintf("resp_rc41c_%d", hit)
		inTok, outTok := 40, 20
		if extra := int(overrunTokens.Load()); extra > 0 {
			inTok = extra
			outTok = extra
		}
		_, _ = fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":%q,\"model\":%q,\"status\":\"in_progress\"}}\n\n", id, body.Model)
		_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"planned\"}\n\n")
		_, _ = fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":%q,\"model\":%q,\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":%d,\"output_tokens\":%d,\"total_tokens\":%d}}}\n\n",
			id, body.Model, inTok, outTok, inTok+outTok)
		w.(http.Flusher).Flush()
	}))
	t.Cleanup(upstream.Close)

	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	httpClient := service.GetHttpClient()
	oldTransport := httpClient.Transport
	var blocked atomic.Int32
	transport := &http.Transport{Proxy: nil}
	uTarget, err := url.Parse(upstream.URL)
	require.NoError(t, err)
	localLoopback := partialImageLoopbackTransport{url: upstream.URL, base: transport, blocked: &blocked}
	httpClient.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme == "https" && req.URL.Host == "ai.yunxinapi.com" {
			return (workbenchPinnedLoopback{
				target: uTarget, local: localLoopback,
				origin: "https://ai.yunxinapi.com", path: req.URL.Path,
			}).RoundTrip(req)
		}
		return localLoopback.RoundTrip(req)
	})
	t.Cleanup(func() {
		httpClient.Transport = oldTransport
		transport.CloseIdleConnections()
	})

	pw, err := service.HashZTAPIPassword("synthetic-password")
	require.NoError(t, err)
	userA := model.User{Username: "rc41c-user-a", AffCode: "rc41c-a", Password: pw, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", Quota: 5000000}
	userB := model.User{Username: "rc41c-user-b", AffCode: "rc41c-b", Password: pw, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", Quota: 5000000}
	require.NoError(t, db.Create(&userA).Error)
	require.NoError(t, db.Create(&userB).Error)

	baseURL := upstream.URL
	for _, spec := range []struct {
		id     int
		chType int
		source string
		public string
	}{
		{planChanID, constant.ChannelTypeOpenAI, planSource, planPublic},
		{codeChanID, constant.ChannelTypeOpenAI, codeSource, codePublic},
		{auxChanID, constant.ChannelTypeOpenAI, auxSource, auxPublic},
	} {
		ch := model.Channel{
			Id: spec.id, Type: spec.chType, Status: common.ChannelStatusEnabled,
			Name: fmt.Sprintf("rc41c-ch-%d", spec.id), Key: fmt.Sprintf("synthetic-key-%d", spec.id),
			BaseURL: &baseURL, Models: spec.source, Group: "default",
		}
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: spec.source, ChannelId: ch.Id, Enabled: true, Weight: 1}).Error)
		seedWorkbenchRouterPublicModel(t, db, ch.Id, spec.source, spec.public)
	}

	sonnetPub, err := model.GetZTAPIRuntimePublication(codePublic)
	require.NoError(t, err)
	sonnetExec := model.ZTAPIWorkbenchExecution{
		Role:               "project",
		ClientProtocol:     "messages",
		UpstreamProtocol:   "chat-completions",
		SourceModel:        codeSource,
		UpstreamModel:      codeSource,
		PriceSourceID:      sonnetPub.PriceSourceID,
		PriceSourceVersion: sonnetPub.PriceSourceVersion,
		ReceiptSHA256:      strings.Repeat("a", 64),
		PinnedChannelID:    codeChanID,
	}

	engine := gin.New()
	engine.Use(middleware.RequestId(), middleware.I18n(), middleware.BodyStorageCleanup())
	// Mount Responses first-party routes + Messages bridged Claude route against the same DB/wallet.
	MountZTAPIWorkbenchRoutes(engine, 500000)
	msgGroup := engine.Group("/__workbench_budget", middleware.WorkbenchTokenAuth(), func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		middleware.PinZTAPIWorkbenchPublication(c, codePublic, sonnetPub.Version, sonnetPub.SnapshotID, codeChanID)
		c.Request = c.Request.WithContext(model.WithZTAPIWorkbenchExecution(c.Request.Context(), sonnetExec))
		c.Next()
	})
	mountWorkbenchMessagesEndpoints(msgGroup, 500000, func(c *gin.Context) { c.Next() })

	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)

	// Verify manifest advertises both RC41-C capabilities.
	manifestResp, err := srv.Client().Get(srv.URL + "/.well-known/ztapi-workbench")
	require.NoError(t, err)
	manifestRaw, err := io.ReadAll(manifestResp.Body)
	require.NoError(t, err)
	_ = manifestResp.Body.Close()
	require.Equal(t, http.StatusOK, manifestResp.StatusCode)
	var manifest map[string]string
	require.NoError(t, json.Unmarshal(manifestRaw, &manifest))
	require.Equal(t, "wire-bound-v1", manifest["parent_budget"])
	require.Equal(t, "within-pin-v1", manifest["channel_affinity"])

	issueKey := func(uid int, modelName string) string {
		secret, hash, prefix, gErr := common.GenerateZTAPIWorkbenchKey()
		require.NoError(t, gErr)
		tok := model.Token{
			UserId: uid, Name: "workbench-r37-" + uuid.NewString(), KeyHash: hash, KeyPrefix: prefix,
			Status: common.TokenStatusEnabled, RemainQuota: 500000, Group: "",
			ExpiredTime: time.Now().Add(15 * time.Minute).Unix(), ModelLimitsEnabled: true,
			ModelLimits: modelName, WorkbenchOnly: true,
		}
		require.NoError(t, db.Create(&tok).Error)
		return secret
	}

	keyPlanA := issueKey(userA.Id, planPublic)
	keyCodeA := issueKey(userA.Id, codePublic)
	keyAuxA := issueKey(userA.Id, auxPublic)
	keyPlanB := issueKey(userB.Id, planPublic)

	doJSON := func(secret, path string, payload any, headers map[string]string) (int, http.Header, string) {
		var body []byte
		switch v := payload.(type) {
		case string:
			body = []byte(v)
		default:
			var mErr error
			body, mErr = json.Marshal(v)
			require.NoError(t, mErr)
		}
		req, rErr := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(string(body)))
		require.NoError(t, rErr)
		req.Header.Set("Content-Type", "application/json")
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, dErr := srv.Client().Do(req)
		require.NoError(t, dErr)
		defer resp.Body.Close()
		out, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		return resp.StatusCode, resp.Header, string(out)
	}

	responsesWire := func(modelName, prompt string, maxOut int) string {
		return fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":%q}],"stream":true,"store":false,"max_output_tokens":%d}`, modelName, prompt, maxOut)
	}
	messagesWire := func(modelName, prompt string, maxOut int) string {
		return fmt.Sprintf(`{"model":%q,"max_tokens":%d,"stream":true,"messages":[{"role":"user","content":%q}]}`, modelName, maxOut, prompt)
	}

	probeHoldQuota := func(secret, reservePath, modelName, wire string) int64 {
		dryTask := uuid.NewString()
		c, _, r := doJSON(secret, reservePath, map[string]any{
			"task": dryTask, "request": uuid.NewString(), "model": modelName,
			"legs": []map[string]string{{"stage": "main", "wire": wire}},
		}, nil)
		require.Equal(t, http.StatusOK, c, r)
		var parsed struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal([]byte(r), &parsed))
		require.Len(t, parsed.Holds, 1)
		var row model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", parsed.Holds[0].ID).Take(&row).Error)
		relCode, _, relRaw := doJSON(secret, "/__workbench_budget/release", map[string]any{
			"task": dryTask, "hold": parsed.Holds[0].ID,
		}, nil)
		require.Equal(t, http.StatusOK, relCode, relRaw)
		return row.ReservedQuota
	}

	t.Run("gate1_cross_model_and_cross_protocol_parent_budget_blocks_next_reserve", func(t *testing.T) {
		parentID := uuid.NewString()
		sessionID := uuid.NewString()

		planTask := uuid.NewString()
		planWire := responsesWire(planPublic, "draft implementation plan", 1024)
		codeWire := messagesWire(codePublic, "implement planned patch", 1024)
		bigAuxWire := responsesWire(auxPublic, "compact large session", 16384)

		// Reject parent_limit=0 fail-closed instead of silently widening to global task limit.
		zeroLimitCode, _, zeroLimitRaw := doJSON(keyPlanA, "/__workbench_budget/reserve", map[string]any{
			"task": uuid.NewString(), "parent_task": parentID, "parent_limit": 0,
			"request": uuid.NewString(), "model": planPublic,
			"legs": []map[string]string{{"stage": "main", "wire": planWire}},
		}, nil)
		require.Equal(t, http.StatusBadRequest, zeroLimitCode, zeroLimitRaw)

		qPlan := probeHoldQuota(keyPlanA, "/__workbench_budget/reserve", planPublic, planWire)
		qCode := probeHoldQuota(keyCodeA, "/__workbench_budget/messages/reserve", codePublic, codeWire)
		qBigAux := probeHoldQuota(keyAuxA, "/__workbench_budget/reserve", auxPublic, bigAuxWire)

		parentLimit := max(qPlan, qCode) + 200
		require.Greater(t, qBigAux, parentLimit, "bigAuxWire hold must exceed remaining parentLimit after Stage 1 & 2 settle")

		// Execute Stage 1 (/plan on zt-gpt-5.5, Responses)
		code, _, raw := doJSON(keyPlanA, "/__workbench_budget/reserve", map[string]any{
			"task": planTask, "parent_task": parentID, "parent_limit": parentLimit,
			"request": uuid.NewString(), "model": planPublic,
			"legs": []map[string]string{{"stage": "main", "wire": planWire}},
		}, nil)
		require.Equal(t, http.StatusOK, code, raw)
		var hold1 struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal([]byte(raw), &hold1))
		dCode1, _, dRaw1 := doJSON(keyPlanA, "/__workbench_budget/responses", planWire, map[string]string{
			"X-ZTAPI-Hold":    hold1.Holds[0].ID,
			"X-ZTAPI-Task":    planTask,
			"X-ZTAPI-Session": sessionID,
		})
		require.Equal(t, http.StatusOK, dCode1, dRaw1)
		require.Contains(t, dRaw1, "response.completed")

		// Execute Stage 2 (coding on zt-claude-sonnet-5.5, Messages) under SAME parent_task!
		codeTask := uuid.NewString()
		code2, _, raw2 := doJSON(keyCodeA, "/__workbench_budget/messages/reserve", map[string]any{
			"task": codeTask, "parent_task": parentID, "parent_limit": parentLimit,
			"request": uuid.NewString(), "model": codePublic,
			"legs": []map[string]string{{"stage": "main", "wire": codeWire}},
		}, nil)
		require.Equal(t, http.StatusOK, code2, raw2)
		var hold2 struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal([]byte(raw2), &hold2))
		dCode2, _, dRaw2 := doJSON(keyCodeA, "/__workbench_budget/messages", codeWire, map[string]string{
			"X-ZTAPI-Hold":             hold2.Holds[0].ID,
			"X-ZTAPI-Task":             codeTask,
			"X-ZTAPI-Session":          sessionID,
			"X-ZTAPI-Workbench-Stream": "provisional-v1",
		})
		require.Equal(t, http.StatusOK, dCode2, dRaw2)
		var row2 model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", hold2.Holds[0].ID).Take(&row2).Error)
		require.Equal(t, model.ZTAPISettlementSettled, row2.Status, "row2=%+v", row2)
		require.Contains(t, dRaw2, "message_stop")

		// Stage 3 (/compact on zt-gpt-4.1-mini, Responses) under SAME parent_task -> exceeds remaining parent budget -> 402 parent-limit!
		beforeHits := responsesHits.Load()
		auxTask := uuid.NewString()
		code3, hdr3, raw3 := doJSON(keyAuxA, "/__workbench_budget/reserve", map[string]any{
			"task": auxTask, "parent_task": parentID, "parent_limit": parentLimit,
			"request": uuid.NewString(), "model": auxPublic,
			"legs": []map[string]string{{"stage": "main", "wire": bigAuxWire}},
		}, nil)
		require.Equal(t, http.StatusPaymentRequired, code3, raw3)
		require.Equal(t, "task-limit", hdr3.Get("X-ZTAPI-Workbench-Error"))
		require.Equal(t, "parent-limit", hdr3.Get("X-ZTAPI-Workbench-Budget-Reason"))
		require.Equal(t, beforeHits, responsesHits.Load(), "blocked parent-budget child task must never hit upstream")
	})

	t.Run("gate2_single_turn_actual_overrun_settles_truthfully_and_blocks_next_child_reserve", func(t *testing.T) {
		parentID := uuid.NewString()
		task1 := uuid.NewString()
		wire1 := responsesWire(planPublic, "small output budget but large input overrun", 1024)

		// Force upstream to report huge actual usage (e.g., 120,000 input + 120,000 output tokens -> > 200,000 quota),
		// far above the 512-token reserve (~1,000 quota) AND above parentLimit (25,000 quota = 0.05 U).
		overrunTokens.Store(120000)
		defer overrunTokens.Store(0)

		const parentLimit int64 = 25000
		code1, _, raw1 := doJSON(keyPlanA, "/__workbench_budget/reserve", map[string]any{
			"task": task1, "parent_task": parentID, "parent_limit": parentLimit,
			"request": uuid.NewString(), "model": planPublic,
			"legs": []map[string]string{{"stage": "main", "wire": wire1}},
		}, nil)
		require.Equal(t, http.StatusOK, code1, raw1)
		var hold1 struct {
			Holds []struct {
				ID    string `json:"id"`
				Quota int64  `json:"quota"`
			} `json:"holds"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw1), &hold1))

		dCode, _, dRaw := doJSON(keyPlanA, "/__workbench_budget/responses", wire1, map[string]string{
			"X-ZTAPI-Hold": hold1.Holds[0].ID,
			"X-ZTAPI-Task": task1,
		})
		require.Equal(t, http.StatusOK, dCode, dRaw)

		// Redline 2 assertion: Actual ChargedQuota MUST reflect real upstream usage (> ReservedQuota and > parentLimit), NEVER truncated!
		var settledRow model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", hold1.Holds[0].ID).Take(&settledRow).Error)
		require.Equal(t, model.ZTAPISettlementSettled, settledRow.Status)
		require.Greater(t, settledRow.ChargedQuota, settledRow.ReservedQuota, "actual overrun must settle real usage without truncation")
		require.Greater(t, settledRow.ChargedQuota, parentLimit, "actual single-request overrun is never truncated to parentLimit")

		// Now a DIFFERENT child task on a DIFFERENT model under the same parent_task MUST be blocked before dispatch!
		overrunTokens.Store(0)
		task2 := uuid.NewString()
		wire2 := responsesWire(auxPublic, "follow-up compact after overrun", 1024)
		code2, hdr2, raw2 := doJSON(keyAuxA, "/__workbench_budget/reserve", map[string]any{
			"task": task2, "parent_task": parentID, "parent_limit": parentLimit,
			"request": uuid.NewString(), "model": auxPublic,
			"legs": []map[string]string{{"stage": "main", "wire": wire2}},
		}, nil)
		require.Equal(t, http.StatusPaymentRequired, code2, raw2)
		require.Equal(t, "task-limit", hdr2.Get("X-ZTAPI-Workbench-Error"))
		require.Equal(t, "parent-limit", hdr2.Get("X-ZTAPI-Workbench-Budget-Reason"))
	})

	t.Run("gate3_concurrent_child_reserves_and_anti_escape_isolation", func(t *testing.T) {
		wire := responsesWire(planPublic, "concurrent child reserve", 2048)
		perHold := probeHoldQuota(keyPlanA, "/__workbench_budget/reserve", planPublic, wire)
		require.Greater(t, perHold, int64(0))

		// Allow at most 2 concurrent holds across 8 racing child tasks.
		parentID := uuid.NewString()
		parentLimit := perHold*2 + perHold/2

		const workers = 8
		var wg sync.WaitGroup
		codes := make([]int, workers)
		reasons := make([]string, workers)
		childTasks := make([]string, workers)
		for i := 0; i < workers; i++ {
			childTasks[i] = uuid.NewString()
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				c, hdr, _ := doJSON(keyPlanA, "/__workbench_budget/reserve", map[string]any{
					"task": childTasks[idx], "parent_task": parentID, "parent_limit": parentLimit,
					"request": uuid.NewString(), "model": planPublic,
					"legs": []map[string]string{{"stage": "main", "wire": wire}},
				}, nil)
				codes[idx] = c
				reasons[idx] = hdr.Get("X-ZTAPI-Workbench-Budget-Reason")
			}(i)
		}
		wg.Wait()

		okCount, blockedCount := 0, 0
		var acceptedTask string
		for i, c := range codes {
			switch c {
			case http.StatusOK:
				okCount++
				acceptedTask = childTasks[i]
			case http.StatusPaymentRequired:
				blockedCount++
				require.Equal(t, "parent-limit", reasons[i])
			default:
				t.Fatalf("unexpected status %d on concurrent worker %d", c, i)
			}
		}
		require.Equal(t, 2, okCount, "strict parent row lock must admit at most 2 holds")
		require.Equal(t, workers-2, blockedCount)

		// Cross-user hijack attempt on userA's parent_task -> 409 Conflict!
		hijackCode, _, _ := doJSON(keyPlanB, "/__workbench_budget/reserve", map[string]any{
			"task": uuid.NewString(), "parent_task": parentID, "parent_limit": parentLimit,
			"request": uuid.NewString(), "model": planPublic,
			"legs": []map[string]string{{"stage": "main", "wire": wire}},
		}, nil)
		require.Equal(t, http.StatusConflict, hijackCode)

		// Anti-escape: an already parent-linked child task cannot omit parent_task or switch parent_task!
		escapeCode, _, _ := doJSON(keyPlanA, "/__workbench_budget/reserve", map[string]any{
			"task": acceptedTask,
			"request": uuid.NewString(), "model": planPublic,
			"legs": []map[string]string{{"stage": "main", "wire": wire}},
		}, nil)
		require.Equal(t, http.StatusConflict, escapeCode)

		switchParentCode, _, _ := doJSON(keyPlanA, "/__workbench_budget/reserve", map[string]any{
			"task": acceptedTask, "parent_task": uuid.NewString(), "parent_limit": parentLimit * 10,
			"request": uuid.NewString(), "model": planPublic,
			"legs": []map[string]string{{"stage": "main", "wire": wire}},
		}, nil)
		require.Equal(t, http.StatusConflict, switchParentCode)
	})
}

func TestRC41CWithinPinSessionAffinityAndPrefixStability(t *testing.T) {
	t.Setenv(workbenchPilotConfigEnv, "")
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_HOSTED_SEARCH_ENABLED", "0")
	translate := common.TranslateMessage
	require.NoError(t, i18n.Init())
	t.Cleanup(func() { common.TranslateMessage = translate })
	initializeRouterRelayTestColumnNames(t)
	db := setupZTAPIAuthRouterTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.Ability{}, &model.BalanceLedger{}, &model.BillingRefundPending{},
		&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementFinalizationIntent{},
		&model.ZTAPIWorkbenchTask{}, &model.ZTAPIWorkbenchParentBudget{}, &model.ZTAPIWorkbenchParentTaskLink{},
		&model.ZTAPIModelConfig{}, &model.ZTAPIModelPriceSource{},
		&model.ZTAPIModelPublicationSnapshot{}, &model.ZTAPIHealthState{},
	))
	require.NoError(t, model.MigrateZTAPISupplierRefund(db))
	require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
	require.NoError(t, model.MigrateZTAPISettlementLogOutbox(db))
	require.NoError(t, model.MigrateLogDBZTAPISettlementLogs(db))
	require.NoError(t, model.MigrateZTAPIFinanceAlerts(db))

	oldRate, oldBatch, oldQuota, oldMemCache := setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit, common.MemoryCacheEnabled
	setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = false, false, 500000
	t.Cleanup(func() {
		setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit, common.MemoryCacheEnabled = oldRate, oldBatch, oldQuota, oldMemCache
		model.InvalidateZTAPIAliasCache()
	})
	ratio_setting.InitRatioSettings()
	service.InitTokenEncoders()

	const (
		sourceModel = "gpt-5.5"
		publicModel = "zt-gpt-5.5"
		chanA       = 47
		chanB       = 48
		chanOut     = 99 // Enabled in DB/Abilities, NOT in publication AllowedChannelIDs!
	)

	var seenAuthKeys sync.Map
	var lastAuthKey atomic.Value
	var leakedSessionHeader atomic.Bool

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		if r.Header.Get("X-ZTAPI-Session") != "" {
			leakedSessionHeader.Store(true)
		}
		auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		lastAuthKey.Store(auth)
		seenAuthKeys.Store(auth, true)

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_aff\",\"model\":%q,\"status\":\"in_progress\"}}\n\n", sourceModel)
		_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"sticky\"}\n\n")
		_, _ = fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_aff\",\"model\":%q,\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":20,\"output_tokens\":4,\"total_tokens\":24}}}\n\n", sourceModel)
		w.(http.Flusher).Flush()
	}))
	t.Cleanup(upstream.Close)

	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	httpClient := service.GetHttpClient()
	oldTransport := httpClient.Transport
	var blocked atomic.Int32
	transport := &http.Transport{Proxy: nil}
	uTarget, err := url.Parse(upstream.URL)
	require.NoError(t, err)
	localLoopback := partialImageLoopbackTransport{url: upstream.URL, base: transport, blocked: &blocked}
	httpClient.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme == "https" && req.URL.Host == "ai.yunxinapi.com" {
			return (workbenchPinnedLoopback{
				target: uTarget, local: localLoopback,
				origin: "https://ai.yunxinapi.com", path: req.URL.Path,
			}).RoundTrip(req)
		}
		return localLoopback.RoundTrip(req)
	})
	t.Cleanup(func() {
		httpClient.Transport = oldTransport
		transport.CloseIdleConnections()
	})

	pw, err := service.HashZTAPIPassword("synthetic-password")
	require.NoError(t, err)
	user := model.User{Username: "rc41c-aff-user", AffCode: "rc41c-aff", Password: pw, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", Quota: 5000000}
	require.NoError(t, db.Create(&user).Error)

	baseURL := upstream.URL
	for _, id := range []int{chanA, chanB, chanOut} {
		ch := model.Channel{
			Id: id, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
			Name: fmt.Sprintf("aff-ch-%d", id), Key: fmt.Sprintf("key-ch-%d", id),
			BaseURL: &baseURL, Models: sourceModel, Group: "default",
		}
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: sourceModel, ChannelId: id, Enabled: true, Weight: 10}).Error)
	}
	// Only authorize chanA (47) and chanB (48) in the publication snapshot; chanOut (99) is unauthorized!
	seedWorkbenchRouterPublicModel(t, db, chanA, sourceModel, publicModel, chanB)

	secret, hash, prefix, err := common.GenerateZTAPIWorkbenchKey()
	require.NoError(t, err)
	tok := model.Token{
		UserId: user.Id, Name: "workbench-r37-" + uuid.NewString(), KeyHash: hash, KeyPrefix: prefix,
		Status: common.TokenStatusEnabled, RemainQuota: 2000000, Group: "",
		ExpiredTime: time.Now().Add(15 * time.Minute).Unix(), ModelLimitsEnabled: true,
		ModelLimits: publicModel, WorkbenchOnly: true,
	}
	require.NoError(t, db.Create(&tok).Error)

	engine := gin.New()
	engine.Use(middleware.RequestId(), middleware.I18n(), middleware.BodyStorageCleanup())
	MountZTAPIWorkbenchRoutes(engine, 2000000)

	// Also mount a single-channel pinned sub-route to prove single-channel release pin is never overridden by session affinity!
	pub, err := model.GetZTAPIRuntimePublication(publicModel)
	require.NoError(t, err)
	pinnedBase := engine.Group("/__pinned_check", middleware.WorkbenchTokenAuth(), func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		middleware.PinZTAPIWorkbenchPublication(c, publicModel, pub.Version, pub.SnapshotID, chanA)
		c.Next()
	})
	pinnedBase.POST("/reserve", controller.ReserveZTAPIWorkbench(2000000))
	pinnedBase.POST("/responses", func(c *gin.Context) {
		if !bindInboundWorkbenchSessionHeader(c, workbenchResponsesProtocol) {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		c.Request.URL.Path = "/v1/responses"
		c.Request.RequestURI = "/v1/responses"
		c.Next()
	}, middleware.Distribute(), controller.RelayZTAPIWorkbench)

	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)

	dispatchTurn := func(taskID, sessionID, endpoint string) (int, string) {
		wire := fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":"turn"}],"stream":true,"store":false,"max_output_tokens":1024}`, publicModel)
		rBody, _ := json.Marshal(map[string]any{
			"task": taskID, "request": uuid.NewString(), "model": publicModel,
			"legs": []map[string]string{{"stage": "main", "wire": wire}},
		})
		reservePath := "/__workbench_budget/reserve"
		if strings.HasPrefix(endpoint, "/__pinned_check/") {
			reservePath = "/__pinned_check/reserve"
		}
		rReq, _ := http.NewRequest(http.MethodPost, srv.URL+reservePath, strings.NewReader(string(rBody)))
		rReq.Header.Set("Content-Type", "application/json")
		rReq.Header.Set("Authorization", "Bearer "+secret)
		rResp, rErr := srv.Client().Do(rReq)
		require.NoError(t, rErr)
		rOut, _ := io.ReadAll(rResp.Body)
		_ = rResp.Body.Close()
		require.Equal(t, http.StatusOK, rResp.StatusCode, string(rOut))
		var parsed struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal(rOut, &parsed))

		dReq, _ := http.NewRequest(http.MethodPost, srv.URL+endpoint, strings.NewReader(wire))
		dReq.Header.Set("Content-Type", "application/json")
		dReq.Header.Set("Authorization", "Bearer "+secret)
		dReq.Header.Set("X-ZTAPI-Hold", parsed.Holds[0].ID)
		dReq.Header.Set("X-ZTAPI-Task", taskID)
		if sessionID != "" {
			dReq.Header.Set("X-ZTAPI-Session", sessionID)
		}
		dResp, dErr := srv.Client().Do(dReq)
		require.NoError(t, dErr)
		_, _ = io.ReadAll(dResp.Body)
		_ = dResp.Body.Close()
		if dResp.StatusCode != http.StatusOK {
			relReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/__workbench_budget/release",
				strings.NewReader(fmt.Sprintf(`{"task":%q,"hold":%q}`, taskID, parsed.Holds[0].ID)))
			relReq.Header.Set("Content-Type", "application/json")
			relReq.Header.Set("Authorization", "Bearer "+secret)
			relResp, relErr := srv.Client().Do(relReq)
			if relErr == nil {
				_ = relResp.Body.Close()
			}
			return dResp.StatusCode, ""
		}
		gotKey, _ := lastAuthKey.Load().(string)
		return dResp.StatusCode, gotKey
	}

	t.Run("gate4_session_sticky_within_allowed_channels_in_db_and_memory_cache_modes", func(t *testing.T) {
		for _, memEnabled := range []bool{false, true} {
			common.MemoryCacheEnabled = memEnabled
			if memEnabled {
				model.InitChannelCache()
			}
			sessionID := uuid.NewString()
			taskID := uuid.NewString()

			var firstKey string
			for turn := 0; turn < 10; turn++ {
				code, hitKey := dispatchTurn(taskID, sessionID, "/__workbench_budget/responses")
				require.Equal(t, http.StatusOK, code)
				require.Contains(t, []string{"key-ch-47", "key-ch-48"}, hitKey, "must never select unauthorized channel 99")
				if turn == 0 {
					firstKey = hitKey
				} else {
					require.Equal(t, firstKey, hitKey, "memCache=%v turn=%d drifted across channels", memEnabled, turn)
				}
			}
			require.False(t, leakedSessionHeader.Load(), "X-ZTAPI-Session must be stripped before upstream")

			// Disable the chosen channel -> must deterministically fail over to the remaining authorized channel, never 99!
			disabledID := chanA
			expectedFallback := "key-ch-48"
			if firstKey == "key-ch-48" {
				disabledID = chanB
				expectedFallback = "key-ch-47"
			}
			require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", disabledID).Update("status", common.ChannelStatusManuallyDisabled).Error)
			if memEnabled {
				model.InitChannelCache()
			}
			code, fallbackKey := dispatchTurn(taskID, sessionID, "/__workbench_budget/responses")
			require.Equal(t, http.StatusOK, code)
			require.Equal(t, expectedFallback, fallbackKey)

			// Re-enable for next iteration / pin test.
			require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", disabledID).Update("status", common.ChannelStatusEnabled).Error)
			if memEnabled {
				model.InitChannelCache()
			}
		}

		// Verify single-channel release pin (chanA=47) is NEVER overridden even for sessions whose HRW prefers chanB=48.
		common.MemoryCacheEnabled = true
		model.InitChannelCache()
		for i := 0; i < 8; i++ {
			sID := uuid.NewString()
			code, pinnedKey := dispatchTurn(uuid.NewString(), sID, "/__pinned_check/responses")
			require.Equal(t, http.StatusOK, code)
			require.Equal(t, "key-ch-47", pinnedKey, "single-channel publication pin must never be overridden by session affinity")
		}

		// Malformed X-ZTAPI-Session header must fail closed with 400 Bad Request.
		badCode, _ := dispatchTurn(uuid.NewString(), "not-a-valid-uuid", "/__workbench_budget/responses")
		require.Equal(t, http.StatusBadRequest, badCode)
	})

	t.Run("gate5_post_conversion_wire_prefix_byte_stability", func(t *testing.T) {
		rawResponses := `{
			"model": "glm-5.3",
			"instructions": "You are a strict coding workbench assistant.",
			"stream": true,
			"store": false,
			"max_output_tokens": 2048,
			"tools": [
				{
					"type": "function",
					"name": "stage_edit",
					"description": "Stage file edit",
					"parameters": {
						"type": "object",
						"properties": {
							"zeta_flag": {"type": "boolean"},
							"alpha_path": {"type": "string"},
							"middle_content": {"type": "string"}
						},
						"required": ["alpha_path", "middle_content"],
						"additionalProperties": false
					}
				},
				{
					"type": "function",
					"name": "read_file",
					"description": "Read project file",
					"parameters": {
						"type": "object",
						"properties": {
							"path": {"type": "string"},
							"start_line": {"type": "integer"}
						},
						"required": ["path"]
					}
				}
			],
			"input": [
				{"role": "user", "content": "Inspect and patch app.js"},
				{"type": "function_call", "call_id": "call_1", "name": "read_file", "arguments": "{\"path\":\"app.js\",\"start_line\":1}"},
				{"type": "function_call_output", "call_id": "call_1", "output": "console.log(1);"}
			]
		}`
		var baselineRespBytes []byte
		for i := 0; i < 50; i++ {
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal([]byte(rawResponses), &req))
			conv, cErr := openaicompat.ResponsesRequestToChatCompletionsRequest(&req)
			require.NoError(t, cErr)
			wire, mErr := common.Marshal(conv.Request)
			require.NoError(t, mErr)
			if i == 0 {
				baselineRespBytes = wire
			} else {
				require.Equal(t, string(baselineRespBytes), string(wire), "Responses->Chat wire drifted at iteration %d", i)
			}
		}

		rawClaude := `{
			"model": "claude-opus-5-5",
			"max_tokens": 2048,
			"stream": true,
			"system": [{"type": "text", "text": "System prefix block", "cache_control": {"type": "ephemeral"}}],
			"tools": [
				{
					"name": "stage_edit",
					"description": "Stage file edit",
					"input_schema": {
						"type": "object",
						"properties": {
							"zeta_flag": {"type": "boolean"},
							"alpha_path": {"type": "string"},
							"middle_content": {"type": "string"}
						},
						"required": ["alpha_path", "middle_content"]
					}
				}
			],
			"messages": [
				{"role": "user", "content": [{"type": "text", "text": "Fix bug"}]},
				{"role": "assistant", "content": [{"type": "tool_use", "id": "toolu_1", "name": "stage_edit", "input": {"zeta_flag": true, "alpha_path": "a.js", "middle_content": "ok"}}]},
				{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "toolu_1", "content": "staged"}]}
			]
		}`
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeOpenAI,
				UpstreamModelName: "claude-opus-5-5",
			},
			OriginModelName: "zt-claude-opus-5.5",
			ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{
				PublicName: "zt-claude-opus-5.5",
			},
		}
		var baselineClaudeBytes []byte
		for i := 0; i < 50; i++ {
			var cReq dto.ClaudeRequest
			require.NoError(t, common.Unmarshal([]byte(rawClaude), &cReq))
			oReq, cErr := service.ClaudeToOpenAIRequest(cReq, info)
			require.NoError(t, cErr)
			wire, mErr := common.Marshal(oReq)
			require.NoError(t, mErr)
			if i == 0 {
				baselineClaudeBytes = wire
			} else {
				require.Equal(t, string(baselineClaudeBytes), string(wire), "Claude->Chat wire drifted at iteration %d", i)
			}
		}
	})
}
