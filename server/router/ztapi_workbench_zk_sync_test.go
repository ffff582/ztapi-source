package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRC45WorkbenchZkSyncSlotPersistenceConcurrencyAuthAndQuotaGate(t *testing.T) {
	t.Setenv(workbenchPilotConfigEnv, "")
	translate := common.TranslateMessage
	require.NoError(t, i18n.Init())
	t.Cleanup(func() { common.TranslateMessage = translate })
	db := setupZTAPIAuthRouterTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ZTAPIWorkbenchZkSyncSlot{}))

	eligibleUser := model.User{
		Username:     "rc45-zk-user",
		Password:     "$2a$10$7EqJtq98hPqEX7fNZaFWoO5m2p5R5jG7F6r3p/7lJ7e9Z1K0N5dK.",
		Status:       common.UserStatusEnabled,
		Quota:        1_500_000, // 3.0 U >= 1.0 U threshold
		UsedQuota:    0,
		AffCode:      "rc45zk01",
		DisplayName:  "RC45 ZK User",
		Group:        "default",
	}
	require.NoError(t, db.Create(&eligibleUser).Error)

	freeloaderUser := model.User{
		Username:     "rc45-zero-user",
		Password:     "$2a$10$7EqJtq98hPqEX7fNZaFWoO5m2p5R5jG7F6r3p/7lJ7e9Z1K0N5dK.",
		Status:       common.UserStatusEnabled,
		Quota:        50_000, // 0.1 U < 1.0 U anti-freeloader threshold
		UsedQuota:    0,
		AffCode:      "rc45zk02",
		DisplayName:  "RC45 Freeloader",
		Group:        "default",
	}
	require.NoError(t, db.Create(&freeloaderUser).Error)

	otherUser := model.User{
		Username:     "rc45-other-user",
		Password:     "$2a$10$7EqJtq98hPqEX7fNZaFWoO5m2p5R5jG7F6r3p/7lJ7e9Z1K0N5dK.",
		Status:       common.UserStatusEnabled,
		Quota:        2_000_000,
		UsedQuota:    0,
		AffCode:      "rc45zk03",
		DisplayName:  "RC45 Other",
		Group:        "default",
	}
	require.NoError(t, db.Create(&otherUser).Error)

	engine := gin.New()
	MountZTAPIWorkbenchRoutes(engine, 500_000)
	// Test authenticated /api/workbench/zk-sync/slot via clean auth context injector
	authed := engine.Group("/api/workbench", func(c *gin.Context) {
		rawUid := c.GetHeader("X-Test-Auth-UID")
		switch rawUid {
		case "eligible":
			c.Set("id", eligibleUser.Id)
		case "freeloader":
			c.Set("id", freeloaderUser.Id)
		case "other":
			c.Set("id", otherUser.Id)
		}
		c.Next()
	}, middleware.BodyStorageCleanup())
	authed.GET("/zk-sync/slot", controller.GetZTAPIWorkbenchZkSyncSlot)
	authed.PUT("/zk-sync/slot", controller.PutZTAPIWorkbenchZkSyncSlot)

	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)

	// 1. Check /.well-known/ztapi-workbench advertises zk_sync: "slot-v1"
	mResp, err := srv.Client().Get(srv.URL + "/.well-known/ztapi-workbench")
	require.NoError(t, err)
	defer mResp.Body.Close()
	var manifest map[string]any
	require.NoError(t, json.NewDecoder(mResp.Body).Decode(&manifest))
	require.Equal(t, "slot-v1", manifest["zk_sync"])

	slotAuthHex := strings.Repeat("ab", 32)
	wrongAuthHex := strings.Repeat("cd", 32)
	hash1 := strings.Repeat("11", 32)
	hash2 := strings.Repeat("22", 32)

	callSlot := func(method, who string, body any, slotHdr string) (int, map[string]any) {
		var reader *strings.Reader
		if body != nil {
			b, mErr := json.Marshal(body)
			require.NoError(t, mErr)
			reader = strings.NewReader(string(b))
		} else {
			reader = strings.NewReader("")
		}
		req, rErr := http.NewRequest(method, srv.URL+"/api/workbench/zk-sync/slot", reader)
		require.NoError(t, rErr)
		if who != "" {
			req.Header.Set("X-Test-Auth-UID", who)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if slotHdr != "" {
			req.Header.Set("X-ZTAPI-ZK-Slot-Auth", slotHdr)
		}
		resp, dErr := srv.Client().Do(req)
		require.NoError(t, dErr)
		defer resp.Body.Close()
		var out map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		return resp.StatusCode, out
	}

	// 2. Anti-freeloader gate: 0.1 U account cannot store ciphertext blobs
	code, out := callSlot(http.MethodPut, "freeloader", model.ZTAPIWorkbenchZkEnvelopeInput{
		AccountID:        freeloaderUser.Id,
		KeyID:            "key_rc45_freeloader_01",
		KDF:              "scrypt",
		SlotAuthToken:    slotAuthHex,
		SaltBase64:       "c2FsdDE2Ynl0ZXN0ZXN0MTI=",
		BaseRevision:     0,
		PrevHash:         model.ZTAPIWorkbenchZkGenesisHash,
		Revision:         1,
		NonceBase64:      "bm9uY2UyNGJ5dGVzdGVzdDEyMzQ1Njc4",
		CiphertextBase64: "Y2lwaGVydGV4dA==",
		TagBase64:        "dGFnMTZieXRlc3Rlc3QxMg==",
		EnvelopeHash:     hash1,
	}, "")
	require.Equal(t, http.StatusForbidden, code)
	require.Equal(t, "ZK_SYNC_QUOTA_REQUIRED", out["code"])

	// 3. Initial GET on empty slot returns data: nil
	code, out = callSlot(http.MethodGet, "eligible", nil, "")
	require.Equal(t, http.StatusOK, code)
	require.Nil(t, out["data"])

	// 4. Eligible user pushes Rev 1 -> 200 OK; SQL row never stores raw slotAuthToken
	code, out = callSlot(http.MethodPut, "eligible", model.ZTAPIWorkbenchZkEnvelopeInput{
		AccountID:        eligibleUser.Id,
		KeyID:            "key_rc45_eligible_0001",
		KDF:              "scrypt",
		SlotAuthToken:    slotAuthHex,
		SaltBase64:       "c2FsdDE2Ynl0ZXN0ZXN0MTI=",
		BaseRevision:     0,
		PrevHash:         model.ZTAPIWorkbenchZkGenesisHash,
		Revision:         1,
		NonceBase64:      "bm9uY2UyNGJ5dGVzdGVzdDEyMzQ1Njc4",
		CiphertextBase64: "ZW5jcnlwdGVkX3JldjFfYmxvYg==",
		TagBase64:        "dGFnMTZieXRlc3Rlc3QxMg==",
		EnvelopeHash:     hash1,
	}, "")
	require.Equal(t, http.StatusOK, code)

	var storedRow model.ZTAPIWorkbenchZkSyncSlot
	require.NoError(t, db.Where("user_id = ?", eligibleUser.Id).First(&storedRow).Error)
	require.NotEqual(t, slotAuthHex, storedRow.SlotAuthSHA256)
	require.Len(t, storedRow.SlotAuthSHA256, 64)

	// 5. Wrong slotAuthToken rejected with 403 ZK_SYNC_AUTH_REJECTED on PUT and GET
	code, out = callSlot(http.MethodGet, "eligible", nil, wrongAuthHex)
	require.Equal(t, http.StatusForbidden, code)
	require.Equal(t, "ZK_SYNC_AUTH_REJECTED", out["code"])

	code, out = callSlot(http.MethodPut, "eligible", model.ZTAPIWorkbenchZkEnvelopeInput{
		AccountID:        eligibleUser.Id,
		KeyID:            "key_rc45_eligible_0001",
		KDF:              "scrypt",
		SlotAuthToken:    wrongAuthHex,
		SaltBase64:       "c2FsdDE2Ynl0ZXN0ZXN0MTI=",
		BaseRevision:     1,
		PrevHash:         hash1,
		Revision:         2,
		NonceBase64:      "bm9uY2UyNGJ5dGVzdGVzdDEyMzQ1Njc4",
		CiphertextBase64: "ZW5jcnlwdGVkX3JldjJfYmxvYg==",
		TagBase64:        "dGFnMTZieXRlc3Rlc3QxMg==",
		EnvelopeHash:     hash2,
	}, "")
	require.Equal(t, http.StatusForbidden, code)
	require.Equal(t, "ZK_SYNC_AUTH_REJECTED", out["code"])

	// 6. Cross-account isolation: otherUser cannot overwrite eligibleUser's accountId
	code, _ = callSlot(http.MethodPut, "other", model.ZTAPIWorkbenchZkEnvelopeInput{
		AccountID:        eligibleUser.Id,
		KeyID:            "key_rc45_eligible_0001",
		KDF:              "scrypt",
		SlotAuthToken:    slotAuthHex,
		SaltBase64:       "c2FsdDE2Ynl0ZXN0ZXN0MTI=",
		BaseRevision:     1,
		PrevHash:         hash1,
		Revision:         2,
		NonceBase64:      "bm9uY2UyNGJ5dGVzdGVzdDEyMzQ1Njc4",
		CiphertextBase64: "ZW5jcnlwdGVkX3JldjJfYmxvYg==",
		TagBase64:        "dGFnMTZieXRlc3Rlc3QxMg==",
		EnvelopeHash:     hash2,
	}, "")
	require.Equal(t, http.StatusBadRequest, code)

	// 7. Push Rev 2 succeeds, while stale BaseRevision=1 concurrent push fails with 409 ZK_SYNC_CONFLICT
	code, _ = callSlot(http.MethodPut, "eligible", model.ZTAPIWorkbenchZkEnvelopeInput{
		AccountID:        eligibleUser.Id,
		KeyID:            "key_rc45_eligible_0001",
		KDF:              "scrypt",
		SlotAuthToken:    slotAuthHex,
		SaltBase64:       "c2FsdDE2Ynl0ZXN0ZXN0MTI=",
		BaseRevision:     1,
		PrevHash:         hash1,
		Revision:         2,
		NonceBase64:      "bm9uY2UyNGJ5dGVzdGVzdDEyMzQ1Njc4",
		CiphertextBase64: "ZW5jcnlwdGVkX3JldjJfYmxvYg==",
		TagBase64:        "dGFnMTZieXRlc3Rlc3QxMg==",
		EnvelopeHash:     hash2,
	}, "")
	require.Equal(t, http.StatusOK, code)

	code, out = callSlot(http.MethodPut, "eligible", model.ZTAPIWorkbenchZkEnvelopeInput{
		AccountID:        eligibleUser.Id,
		KeyID:            "key_rc45_eligible_0001",
		KDF:              "scrypt",
		SlotAuthToken:    slotAuthHex,
		SaltBase64:       "c2FsdDE2Ynl0ZXN0ZXN0MTI=",
		BaseRevision:     1,
		PrevHash:         hash1,
		Revision:         2,
		NonceBase64:      "bm9uY2UyNGJ5dGVzdGVzdDEyMzQ1Njc4",
		CiphertextBase64: "c3RhbGVfb3ZlcndyaXRl",
		TagBase64:        "dGFnMTZieXRlc3Rlc3QxMg==",
		EnvelopeHash:     hash2,
	}, "")
	require.Equal(t, http.StatusConflict, code)
	require.Equal(t, "ZK_SYNC_CONFLICT", out["code"])

	// 8. Public GET never leaks slotAuthToken / SlotAuthSHA256
	code, out = callSlot(http.MethodGet, "eligible", nil, "")
	require.Equal(t, http.StatusOK, code)
	dataMap, ok := out["data"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, float64(2), dataMap["revision"])
	require.NotContains(t, dataMap, "slotAuthToken")
	require.NotContains(t, dataMap, "slotAuthSha256")
}
