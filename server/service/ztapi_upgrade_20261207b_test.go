package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestShouldLogZTAPIRejectedHoldWarnDeduplicatesRecordNotFound24h(t *testing.T) {
	rejectedHoldWarnMu.Lock()
	clear(rejectedHoldWarnAtByMsg)
	rejectedHoldWarnMu.Unlock()

	baseNow := time.Unix(1796646000, 0)
	orphanErr := fmt.Errorf("release hold 096ddc65e28041688c8b06b913cb8c1b: %w", gorm.ErrRecordNotFound)

	require.True(t, shouldLogZTAPIRejectedHoldWarn(orphanErr, baseNow), "first occurrence must log")
	require.False(t, shouldLogZTAPIRejectedHoldWarn(orphanErr, baseNow.Add(time.Minute)), "same orphan hold 1m later must be suppressed")
	require.False(t, shouldLogZTAPIRejectedHoldWarn(orphanErr, baseNow.Add(23*time.Hour)), "same orphan hold 23h later must be suppressed")
	require.True(t, shouldLogZTAPIRejectedHoldWarn(orphanErr, baseNow.Add(25*time.Hour)), "same orphan hold after 24h cooldown must log once again")

	otherOrphan := fmt.Errorf("release hold 11111111111111111111111111111111: %w", gorm.ErrRecordNotFound)
	require.True(t, shouldLogZTAPIRejectedHoldWarn(otherOrphan, baseNow.Add(25*time.Hour+time.Minute)), "different orphan ID must log immediately")
	require.False(t, shouldLogZTAPIRejectedHoldWarn(orphanErr, baseNow.Add(25*time.Hour+2*time.Minute)), "second orphan must not evict first orphan cooldown")

	dbErr := errors.New("deadlock found when trying to get lock")
	require.True(t, shouldLogZTAPIRejectedHoldWarn(dbErr, baseNow.Add(25*time.Hour+2*time.Minute)), "non-ErrRecordNotFound must always log")
	require.True(t, shouldLogZTAPIRejectedHoldWarn(dbErr, baseNow.Add(25*time.Hour+3*time.Minute)), "non-ErrRecordNotFound must never be suppressed")
}

func TestSupplierBalanceMonitorAndQuotaExhaustedSilentAlerts(t *testing.T) {
	ztapiSupplierAlertMu.Lock()
	ztapiSupplierLowAlertSentUnix = map[string]int64{}
	ztapiSupplierQuotaAlertSentUnix = map[int]int64{}
	ztapiSupplierUnlimitedUntilUnix = map[string]int64{}
	ztapiSupplierAlertMu.Unlock()

	var tgMessages []string
	tgTransport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(req.Body)
		require.Contains(t, string(raw), `"disable_notification":true`)
		tgMessages = append(tgMessages, string(raw))
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":901,"date":1796646000}}`)),
		}, nil
	})
	cfg := DefaultZTAPIHealthWorkerConfig()
	cfg.TelegramBotToken = "123456789:ABCDEFGHIJKLMN_opqrstuvwxyz123456"
	cfg.TelegramChatID = "-1001234567890"
	cfg.TelegramConfigured = true
	cfg.AlertTransport = tgTransport

	var dsAvailable atomic.Bool
	dsAvailable.Store(false)
	dsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/user/balance", r.URL.Path)
		if !dsAvailable.Load() {
			_, _ = w.Write([]byte(`{"is_available":false,"balance_infos":[{"currency":"CNY","total_balance":"-0.07"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"200.00"}]}`))
	}))
	defer dsServer.Close()

	xcServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/usage/token/", r.URL.Path)
		if r.Header.Get("Authorization") == "Bearer sk-unlimited-token" {
			_, _ = w.Write([]byte(`{"success":true,"data":{"unlimited_quota":true,"total_available":-5000000}}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":{"unlimited_quota":false,"total_available":5500000}}`))
	}))
	defer xcServer.Close()

	db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })
	require.NoError(t, db.AutoMigrate(&model.Channel{}))

	dsBase := dsServer.URL
	xcBase := xcServer.URL
	require.NoError(t, db.Create(&model.Channel{
		Id:      101,
		Name:    "DeepSeek Test",
		Status:  common.ChannelStatusEnabled,
		BaseURL: &dsBase,
		Key:     "sk-ds-test-1",
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id:      102,
		Name:    "Xcloud Unlimited",
		Status:  common.ChannelStatusEnabled,
		BaseURL: &xcBase,
		Key:     "sk-unlimited-token",
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id:      103,
		Name:    "Xcloud Finite Low",
		Status:  common.ChannelStatusEnabled,
		BaseURL: &xcBase,
		Key:     "sk-finite-low",
	}).Error)

	now := time.Unix(1796646000, 0)
	sent, err := CheckZTAPISupplierBalancesOnce(context.Background(), db, dsServer.Client(), cfg, now, 20.0, 50.0, "")
	require.NoError(t, err)
	require.Equal(t, 2, sent, "DeepSeek low (-0.07 CNY) and Xcloud finite low ($5.50 < $20) should each alert once; unlimited Xcloud must be skipped")
	require.Len(t, tgMessages, 2)

	// Immediate second poll within 12h cooldown sends 0 duplicates.
	sentDup, err := CheckZTAPISupplierBalancesOnce(context.Background(), db, dsServer.Client(), cfg, now.Add(15*time.Minute), 20.0, 50.0, "")
	require.NoError(t, err)
	require.Equal(t, 0, sentDup)

	// After DeepSeek tops up to 200 CNY, its alert state resets cleanly.
	dsAvailable.Store(true)
	_, err = CheckZTAPISupplierBalancesOnce(context.Background(), db, dsServer.Client(), cfg, now.Add(30*time.Minute), 20.0, 50.0, "")
	require.NoError(t, err)
	dsAvailable.Store(false)
	sentAfterReset, err := CheckZTAPISupplierBalancesOnce(context.Background(), db, dsServer.Client(), cfg, now.Add(45*time.Minute), 20.0, 50.0, "")
	require.NoError(t, err)
	require.Equal(t, 1, sentAfterReset, "recovered then re-depleted DeepSeek balance must alert again")

	// Event-driven quota exhausted alert for 403 insufficient_user_quota
	quotaErr := types.WithOpenAIError(types.OpenAIError{
		Message: "user quota is not enough",
		Type:    "new_api_error",
		Code:    "insufficient_user_quota",
	}, http.StatusForbidden)
	require.True(t, NotifyZTAPISupplierQuotaExhaustedWithConfig(context.Background(), cfg, 6, "xcloud New VIP", quotaErr, now, false))
	require.False(t, NotifyZTAPISupplierQuotaExhaustedWithConfig(context.Background(), cfg, 6, "xcloud New VIP", quotaErr, now.Add(10*time.Minute), false))
	require.Len(t, tgMessages, 4)

	// Non-quota 503 error must NOT trigger supplier balance alert
	transient503 := types.WithOpenAIError(types.OpenAIError{
		Message: "server overloaded",
		Type:    "server_error",
		Code:    "server_overloaded",
	}, http.StatusServiceUnavailable)
	require.False(t, NotifyZTAPISupplierQuotaExhaustedWithConfig(context.Background(), cfg, 2, "Yunxin pool", transient503, now, false))

	// Tavily hosted-search low credit monitor
	var tvlyUsed atomic.Int64
	tvlyUsed.Store(940) // 60 remaining <= 100 threshold
	tvlyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/usage", r.URL.Path)
		_, _ = fmt.Fprintf(w, `{"key":{"usage":%d,"limit":null},"account":{"current_plan":"Researcher","plan_usage":%d,"plan_limit":1000}}`, tvlyUsed.Load(), tvlyUsed.Load())
	}))
	defer tvlyServer.Close()

	tvlySecret := filepath.Join(t.TempDir(), "tavily.json")
	require.NoError(t, os.WriteFile(tvlySecret, []byte(fmt.Sprintf(`{"api_key":"tvly-synthetic-test","allowed_endpoints":["%s/search","%s/extract"]}`, tvlyServer.URL, tvlyServer.URL)), 0600))
	sentTvly, err := CheckZTAPISupplierBalancesOnce(context.Background(), nil, tvlyServer.Client(), cfg, now, 20.0, 50.0, tvlySecret)
	require.NoError(t, err)
	require.Equal(t, 1, sentTvly)

	tvlyUsed.Store(10) // monthly reset: 990 remaining > 100 threshold
	sentHealthy, err := CheckZTAPISupplierBalancesOnce(context.Background(), nil, tvlyServer.Client(), cfg, now.Add(30*time.Minute), 20.0, 50.0, tvlySecret)
	require.NoError(t, err)
	require.Equal(t, 0, sentHealthy)

	// TLS certificate expiry silent alert (< 20 days warns once per 24h; > 20 days stays silent)
	ztapiTLSAlertLastSentUnix.Store(0)
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	writeCert := func(notAfter time.Time) string {
		tpl := &x509.Certificate{
			SerialNumber: big.NewInt(1),
			Subject:      pkix.Name{CommonName: "ztapi.vip"},
			NotBefore:    now.Add(-24 * time.Hour),
			NotAfter:     notAfter,
		}
		der, certErr := x509.CreateCertificate(rand.Reader, tpl, tpl, &priv.PublicKey, priv)
		require.NoError(t, certErr)
		p := filepath.Join(t.TempDir(), "cert.pem")
		require.NoError(t, os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600))
		return p
	}
	healthyCert := writeCert(now.Add(59 * 24 * time.Hour))
	warned, err := CheckZTAPITLSCertificateExpiryOnce(context.Background(), cfg, now, 20, healthyCert, "", "ztapi.vip")
	require.NoError(t, err)
	require.False(t, warned)

	expiringCert := writeCert(now.Add(12 * 24 * time.Hour))
	warned, err = CheckZTAPITLSCertificateExpiryOnce(context.Background(), cfg, now, 20, expiringCert, "", "ztapi.vip")
	require.NoError(t, err)
	require.True(t, warned)

	warnedDup, err := CheckZTAPITLSCertificateExpiryOnce(context.Background(), cfg, now.Add(2*time.Hour), 20, expiringCert, "", "ztapi.vip")
	require.NoError(t, err)
	require.False(t, warnedDup)
}
