package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAdminOnlyHostDoesNotServeCustomerOrRelayTraffic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(adminOnlyHost)
	r.Any("/*path", func(c *gin.Context) { c.Status(http.StatusOK) })
	for _, tc := range []struct {
		host, path string
		status     int
	}{
		{"admin.ztapi.vip", "/api/admin/operating-pnl", 200},
		{"admin.ztapi.vip", "/api/channel/", 200},
		{"admin.ztapi.vip", "/api/auth/login", 200},
		{"admin.ztapi.vip", "/v1/messages", 404},
		{"admin.ztapi.vip", "/api/payment/notify", 404},
		{"ztapi.vip", "/api/admin/operating-pnl", 404},
		{"admin.ztapi.vip.example.invalid", "/api/admin/operating-pnl", 404},
	} {
		req := httptest.NewRequest("GET", "https://"+tc.host+tc.path, nil)
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != tc.status {
			t.Errorf("%s %s: got %d, want %d", tc.host, tc.path, res.Code, tc.status)
		}
	}
}
