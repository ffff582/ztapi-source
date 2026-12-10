package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
)

func TestDebtSuspendedCommonUserCanLoginAndRefreshButCannotDeleteSelfOrSurviveAdminBan(t *testing.T) {
	db := setupZTAPIAuthControllerTest(t)
	engine := newZTAPIAuthControllerEngine()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("debt-login-controller-test"))))
	engine.DELETE("/user/self", middleware.UserAuth(), DeleteSelf)

	register := performZTAPIAuthRequest(
		t,
		engine,
		http.MethodPost,
		"/auth/register",
		`{"username":"ylc540888","password":"at-least-ten","captcha_id":"captcha-1","captcha_code":"k7fn"}`,
		nil,
	)
	if register.Code != http.StatusOK {
		t.Fatalf("register fixture: status=%d body=%s", register.Code, register.Body.String())
	}

	var user model.User
	if err := db.Where("username = ?", "ylc540888").First(&user).Error; err != nil {
		t.Fatalf("load registered user: %v", err)
	}

	// Simulate overdraft settlement (status=Disabled, debt_suspended=true, quota=-327003).
	if err := db.Model(&user).Updates(map[string]any{
		"status":         common.UserStatusDisabled,
		"debt_suspended": true,
		"quota":          -327003,
	}).Error; err != nil {
		t.Fatalf("set debt_suspended: %v", err)
	}

	// 1. Console login succeeds so customer can inspect bills and top up.
	login := performZTAPIAuthRequest(
		t,
		engine,
		http.MethodPost,
		"/auth/login",
		`{"username":"ylc540888","password":"at-least-ten"}`,
		nil,
	)
	if login.Code != http.StatusOK {
		t.Fatalf("debt-suspended login status = %d, want 200; body=%s", login.Code, login.Body.String())
	}
	authResp := decodeZTAPIAuthResponse(t, login)
	if !authResp.Success || authResp.Data.AccessToken == "" {
		t.Fatalf("unexpected login payload: %#v", authResp)
	}

	// 2. Refresh rotation also succeeds while debt-suspended.
	var refreshCookie *http.Cookie
	for _, ck := range login.Result().Cookies() {
		if ck.Name == ztAPIRefreshCookieName {
			refreshCookie = ck
			break
		}
	}
	if refreshCookie == nil {
		t.Fatal("missing refresh cookie on login")
	}
	refresh := performZTAPIAuthRequest(
		t,
		engine,
		http.MethodPost,
		"/auth/refresh",
		"",
		refreshCookie,
	)
	if refresh.Code != http.StatusOK {
		t.Fatalf("debt-suspended refresh status = %d, want 200; body=%s", refresh.Code, refresh.Body.String())
	}

	// 3. Indebted user cannot delete their account via DELETE /user/self to erase debt.
	delReq := httptest.NewRequest(http.MethodDelete, "/user/self", nil)
	delReq.Header.Set("Authorization", "Bearer "+authResp.Data.AccessToken)
	delReq.Header.Set("New-Api-User", fmt.Sprint(user.Id))
	delRec := httptest.NewRecorder()
	engine.ServeHTTP(delRec, delReq)
	if strings.Contains(delRec.Body.String(), `"success":true`) {
		t.Fatalf("DELETE /user/self unexpectedly succeeded for indebted user: %s", delRec.Body.String())
	}
	var reloaded model.User
	if err := db.First(&reloaded, user.Id).Error; err != nil {
		t.Fatalf("indebted user was deleted: %v", err)
	}

	// 4. Explicit admin disable clears debt_suspended and immediately blocks console login.
	if err := db.Model(&user).Update("debt_suspended", false).Error; err != nil {
		t.Fatalf("explicitly ban user: %v", err)
	}
	bannedLogin := performZTAPIAuthRequest(
		t,
		engine,
		http.MethodPost,
		"/auth/login",
		`{"username":"ylc540888","password":"at-least-ten"}`,
		nil,
	)
	if bannedLogin.Code != http.StatusUnauthorized {
		t.Fatalf("explicitly banned login status = %d, want 401; body=%s", bannedLogin.Code, bannedLogin.Body.String())
	}
}
