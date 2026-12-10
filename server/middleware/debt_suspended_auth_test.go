package middleware

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

func TestTokenAuthDistinguishesDebtSuspendedFromAdminBan(t *testing.T) {
	fixture := setupRelaySecurityFixture(t, "zt-claude-fable-5")
	origQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500_000
	t.Cleanup(func() { common.QuotaPerUnit = origQuotaPerUnit })

	// 1. Settle user into overdraft suspension (like YLC540888: -327003 = -0.654006 U).
	if err := fixture.db.Model(fixture.user).Updates(map[string]any{
		"status":         common.UserStatusDisabled,
		"debt_suspended": true,
		"quota":          -327003,
	}).Error; err != nil {
		t.Fatalf("mark user debt_suspended: %v", err)
	}

	// OpenAI /v1/chat/completions must reject with explicit overdraft guidance & insufficient_user_quota.
	recOpenAI, called := performTokenAuthRequest(
		t,
		http.MethodPost,
		"/v1/chat/completions",
		"203.0.113.10:12345",
		func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+fixture.plaintext)
			r.Header.Set("Accept-Language", "zh-CN")
		},
		false,
	)
	if called {
		t.Fatal("relay handler must not execute for debt-suspended user")
	}
	if recOpenAI.Code != http.StatusForbidden {
		t.Fatalf("OpenAI status = %d, want 403; body=%s", recOpenAI.Code, recOpenAI.Body.String())
	}
	var openAIBody struct {
		Error struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recOpenAI.Body.Bytes(), &openAIBody); err != nil {
		t.Fatalf("decode OpenAI error: %v", err)
	}
	if openAIBody.Error.Code != string(types.ErrorCodeInsufficientUserQuota) {
		t.Fatalf("OpenAI error code = %q, want %q", openAIBody.Error.Code, types.ErrorCodeInsufficientUserQuota)
	}
	if !strings.Contains(openAIBody.Error.Message, "0.654006 U") || strings.Contains(openAIBody.Error.Message, "封禁") {
		t.Fatalf("OpenAI error message = %q, want overdraft guidance without ban wording", openAIBody.Error.Message)
	}

	// Claude Code /v1/messages must also return Anthropic error envelope with overdraft guidance.
	recClaude, claudeCalled := performTokenAuthRequest(
		t,
		http.MethodPost,
		"/v1/messages",
		"203.0.113.10:12345",
		func(r *http.Request) {
			r.Header.Set("x-api-key", fixture.plaintext)
			r.Header.Set("Accept-Language", "zh-CN")
		},
		false,
	)
	if claudeCalled || recClaude.Code != http.StatusForbidden {
		t.Fatalf("Claude status = %d called=%v; body=%s", recClaude.Code, claudeCalled, recClaude.Body.String())
	}
	if !strings.Contains(recClaude.Body.String(), "0.654006 U") || strings.Contains(recClaude.Body.String(), "封禁") {
		t.Fatalf("Claude error body = %s, want overdraft guidance without ban wording", recClaude.Body.String())
	}

	// TokenAuthReadOnly (/api/usage/token) must also return overdraft guidance rather than ban wording.
	recRO, roCalled := performTokenAuthRequest(
		t,
		http.MethodGet,
		"/api/usage/token",
		"203.0.113.10:12345",
		func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+fixture.plaintext)
			r.Header.Set("Accept-Language", "zh-CN")
		},
		true,
	)
	if roCalled || recRO.Code != http.StatusForbidden {
		t.Fatalf("ReadOnly status = %d called=%v; body=%s", recRO.Code, roCalled, recRO.Body.String())
	}
	if !strings.Contains(recRO.Body.String(), "0.654006 U") || strings.Contains(recRO.Body.String(), "封禁") {
		t.Fatalf("ReadOnly body = %s, want overdraft guidance", recRO.Body.String())
	}

	// 2. Explicit admin ban (debt_suspended = false) must still return "用户已被封禁".
	if err := fixture.db.Model(fixture.user).Update("debt_suspended", false).Error; err != nil {
		t.Fatalf("clear debt_suspended: %v", err)
	}
	recBanned, bannedCalled := performTokenAuthRequest(
		t,
		http.MethodPost,
		"/v1/chat/completions",
		"203.0.113.10:12345",
		func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+fixture.plaintext)
			r.Header.Set("Accept-Language", "zh-CN")
		},
		false,
	)
	if bannedCalled || recBanned.Code != http.StatusForbidden {
		t.Fatalf("Banned status = %d called=%v", recBanned.Code, bannedCalled)
	}
	if !strings.Contains(recBanned.Body.String(), "用户已被封禁") {
		t.Fatalf("Banned body = %s, want 用户已被封禁", recBanned.Body.String())
	}
}

func TestDebtSuspendedCommonUserCanAccessConsoleSelfServiceButNotPlaygroundOrAdmin(t *testing.T) {
	db, user := setupZTAPIUserAuthTest(t)
	if err := i18n.Init(); err != nil {
		t.Fatalf("init i18n: %v", err)
	}
	origQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500_000
	t.Cleanup(func() { common.QuotaPerUnit = origQuotaPerUnit })

	if err := db.Model(user).Updates(map[string]any{
		"status":         common.UserStatusDisabled,
		"debt_suspended": true,
		"quota":          -500000,
	}).Error; err != nil {
		t.Fatalf("mark user debt_suspended: %v", err)
	}

	jwtToken, err := service.IssueZTAPIAccessToken(user.Id, time.Now().UTC())
	if err != nil {
		t.Fatalf("issue JWT: %v", err)
	}

	// 1. ZTAPIUserAuth (/api/auth/session, /api/log/self, /api/token) allows debt-suspended common user.
	assertZTAPIUserAuthStatus(t, jwtToken, http.StatusNoContent)

	// 2. UserAuth (/api/user/self, /api/user/topup/*) allows debt-suspended common user,
	//    while /pg/chat/completions (UserAuth + RequireActiveUserForRelay) blocks them!
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("debt-self-service-test"))))
	engine.GET("/api/user/self", UserAuth(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	engine.POST("/pg/chat/completions", UserAuth(), RequireActiveUserForRelay(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	engine.GET("/api/admin/overview", AdminPermissionAuth(common.PermissionOverviewRead), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	reqSelf := httptest.NewRequest(http.MethodGet, "/api/user/self", nil)
	reqSelf.Header.Set("Authorization", "Bearer "+jwtToken)
	reqSelf.Header.Set("New-Api-User", fmt.Sprint(user.Id))
	recSelf := httptest.NewRecorder()
	engine.ServeHTTP(recSelf, reqSelf)
	if recSelf.Code != http.StatusNoContent {
		t.Fatalf("GET /api/user/self status = %d, want 204; body=%s", recSelf.Code, recSelf.Body.String())
	}

	reqPG := httptest.NewRequest(http.MethodPost, "/pg/chat/completions", nil)
	reqPG.Header.Set("Authorization", "Bearer "+jwtToken)
	reqPG.Header.Set("New-Api-User", fmt.Sprint(user.Id))
	reqPG.Header.Set("Accept-Language", "zh-CN")
	recPG := httptest.NewRecorder()
	engine.ServeHTTP(recPG, reqPG)
	if recPG.Code != http.StatusForbidden || !strings.Contains(recPG.Body.String(), "1.00 U") || !strings.Contains(recPG.Body.String(), string(types.ErrorCodeInsufficientUserQuota)) {
		t.Fatalf("POST /pg/chat/completions status = %d, body=%s; want 403 insufficient_user_quota with 1.00 U overdraft", recPG.Code, recPG.Body.String())
	}

	// 3. Staff/admin accounts must NEVER pass ZTAPIUserAuth or AdminPermissionAuth when disabled, even if debt_suspended=true.
	if err := db.Model(user).Update("role", common.RoleAdminUser).Error; err != nil {
		t.Fatalf("promote user to admin: %v", err)
	}
	assertZTAPIUserAuthStatus(t, jwtToken, http.StatusUnauthorized)

	reqAdmin := httptest.NewRequest(http.MethodGet, "/api/admin/overview", nil)
	reqAdmin.Header.Set("Authorization", "Bearer "+jwtToken)
	reqAdmin.Header.Set("New-Api-User", fmt.Sprint(user.Id))
	recAdmin := httptest.NewRecorder()
	engine.ServeHTTP(recAdmin, reqAdmin)
	if recAdmin.Code == http.StatusNoContent {
		t.Fatal("disabled admin unexpectedly passed AdminPermissionAuth")
	}
}
