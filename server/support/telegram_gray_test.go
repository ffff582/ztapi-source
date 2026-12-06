package support

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

const grayID = "bc805c91-265c-41b6-809b-d8f258f6b3af"
const grayHex = "c4808b137aa9025891afed101d889fcd"

type grayRoundTrip func(*http.Request) (*http.Response, error)

func (f grayRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func grayReader(t *testing.T) *Reader {
	t.Helper()
	db := sourceTestDB(t)
	for _, sql := range []string{
		"ALTER TABLE users ADD COLUMN quota BIGINT",
		"ALTER TABLE ztapi_health_events ADD COLUMN source TEXT DEFAULT 'real'",
		"ALTER TABLE ztapi_health_events ADD COLUMN stale_generation BOOLEAN DEFAULT 0",
		"ALTER TABLE ztapi_request_settlements ADD COLUMN operation_id TEXT",
		"ALTER TABLE ztapi_request_settlements ADD COLUMN initial_reserved_quota BIGINT",
		"ALTER TABLE ztapi_request_settlements ADD COLUMN token_charged_quota BIGINT DEFAULT 0",
		"ALTER TABLE ztapi_request_settlements ADD COLUMN last_ledger_id BIGINT",
		"CREATE TABLE balance_ledgers (id INTEGER PRIMARY KEY,user_id INTEGER,request_id TEXT,idempotency_key TEXT,source_type TEXT,delta BIGINT)",
	} {
		require.NoError(t, db.Exec(sql).Error)
	}
	return &Reader{DB: db, Now: func() time.Time { return sourceTestNow }, CatalogURL: "https://catalog.invalid/api/pricing", HTTPClient: &http.Client{Transport: grayRoundTrip(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "https://catalog.invalid/api/pricing", req.URL.String())
		require.Empty(t, req.Header.Get("Authorization"))
		require.Empty(t, req.Header.Get("Cookie"))
		require.Empty(t, req.Header.Get("New-Api-User"))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"success":true,"data":[{"model_name":"zt-model","connectivity_status":"standby"},{"model_name":"zt-unknown-light","connectivity_status":"private-marker"}]}`))}, nil
	})}}
}

func grayEvent(t *testing.T, r *Reader, id string, ago int, result, reason string, status int) {
	t.Helper()
	normalized := types.ClassifyZTAPIHealthSignal("real", types.ZTAPIHealthOutcome{Result: result, Reason: reason})
	result, reason = normalized.Result, normalized.Reason
	sourceInsert(t, r.DB, "ztapi_health_events", map[string]any{"execution_id": fmt.Sprint("exec-", ago), "request_id": id, "public_model": "zt-model", "completed_at": sourceTestNow.Unix() - int64(ago), "result": result, "reason": reason, "http_status": status, "result_valid": result == "success"})
}

func TestGrayHealthWindowsAndAttribution(t *testing.T) {
	r := grayReader(t)
	ctx := context.Background()
	read := func(escalate bool) string {
		t.Helper()
		v, err := r.PublicModelHealth(ctx, "zt-model")
		require.NoError(t, err)
		require.Equal(t, "standby", v.Light)
		require.Equal(t, escalate, v.Escalate)
		return v.Summary
	}
	empty := read(false)
	grayEvent(t, r, "ancient", 301, "failure", "upstream_http_error", 503)
	require.Equal(t, empty, read(false))
	grayEvent(t, r, "old", 240, "success", "valid_output", 200)
	require.NotEqual(t, empty, read(false))
	grayEvent(t, r, "old-failure", 181, "failure", "upstream_auth", 403)
	grayEvent(t, r, "one", 130, "failure", "upstream_auth", 403)
	grayEvent(t, r, "one", 125, "failure", "upstream_http_error", 502)
	grayEvent(t, r, "two", 100, "failure", "upstream_http_error", 502)
	read(false)
	grayEvent(t, r, "permission", 95, "excluded", "user_permission", 403)
	grayEvent(t, r, "three", 90, "failure", "upstream_http_error", 502)
	read(false)
	grayEvent(t, r, "four", 70, "failure", "upstream_model_permission", 403)
	grayEvent(t, r, "five", 3, "failure", "upstream_http_error", 503)
	read(true)
	grayEvent(t, r, "success", 2, "success", "valid_output", 200)
	grayEvent(t, r, "future", -1, "failure", "upstream_http_error", 503)
	read(false)
	_, err := r.PublicModelHealth(ctx, "zt-hidden")
	require.ErrorIs(t, err, ErrNotFound)
	v, err := r.PublicModelHealth(ctx, "zt-unknown-light")
	require.NoError(t, err)
	require.Equal(t, "unknown", v.Light)
}

func TestGrayPublicDiagnosisExactAndProvenRelease(t *testing.T) {
	r := grayReader(t)
	ctx := context.Background()
	sourceHealth(t, r.DB, 7, grayID, sourceTestNow, "upstream_http_error", 503, "{}")
	sourceInsert(t, r.DB, "ztapi_request_settlements", map[string]any{"id": 72, "request_id": grayID, "user_id": 7, "public_model": "zt-model", "status": "released", "reserved_quota": 501, "initial_reserved_quota": 501, "charged_quota": 0, "operation_id": "unit", "last_ledger_id": 2, "created_at": sourceTestNow})
	read := func(state string) {
		t.Helper()
		v, err := r.PublicDiagnoseRequest(ctx, grayID)
		require.NoError(t, err)
		require.Equal(t, bridgeapi.PublicDiagnosis{Model: "zt-model", Time: sourceTestNow.Format(time.RFC3339), Settlement: state, HTTPStatus: 503}, v)
	}
	read("unknown")
	for i, pair := range []struct {
		kind, key string
		delta     int
	}{{"usage_reservation", "begin", -501}, {"billing_refund", "release", 500}} {
		sourceInsert(t, r.DB, "balance_ledgers", map[string]any{"id": i + 1, "request_id": grayID, "user_id": 7, "source_type": pair.kind, "idempotency_key": "ztapi:unit:" + pair.key, "delta": pair.delta})
	}
	read("unknown")
	require.NoError(t, r.DB.Exec("UPDATE balance_ledgers SET delta=501 WHERE id=2").Error)
	read("released")
	require.NoError(t, r.DB.Exec("UPDATE ztapi_request_settlements SET user_id=8").Error)
	_, err := r.PublicDiagnoseRequest(ctx, grayID)
	require.ErrorIs(t, err, ErrNotFound)
	for _, id := range []string{grayID[:20], grayID + "%", strings.Replace(grayID, "-4", "-3", 1), strings.Repeat("1", 32), "00000000000000000000000000000042", "0123456789abcdef0123456789abcdef", "00000000-0000-4000-8000-000000000001", grayHex} {
		_, err := r.PublicDiagnoseRequest(ctx, id)
		require.ErrorIs(t, err, ErrNotFound)
	}
	sourceHealth(t, r.DB, 7, grayHex, sourceTestNow, "valid_output", 200, "{}")
	sourceReadOnly(t, r.DB)
	v, err := r.PublicDiagnoseRequest(ctx, grayHex)
	require.NoError(t, err)
	require.Equal(t, "unknown", v.Settlement)
}

func TestGrayBridgePrivateSnapshotAndPublicWire(t *testing.T) {
	b, _, _, _ := bindingHarness(t)
	r := grayReader(t)
	b.source = r
	ctx := context.Background()
	for i := 7; i <= 8; i++ {
		sourceInsert(t, r.DB, "users", map[string]any{"id": i, "quota": i * 500000, "role": 1, "status": 1})
	}
	for i := 0; i < 7; i++ {
		sourceHealth(t, r.DB, 7, fmt.Sprint("own-", i), sourceTestNow.Add(-time.Duration(i)*time.Minute), "valid_output", 200, "{}")
	}
	sourceHealth(t, r.DB, 8, grayID, sourceTestNow, "valid_output", 200, "{}")
	in := bridgeapi.Request{Action: "private_account_snapshot", TelegramID: 41}
	v, err := b.Execute(ctx, in)
	require.ErrorIs(t, err, ErrNotFound)
	require.Nil(t, v.AccountSnapshot)
	bindTestUser(t, b, 7, 41, "account-one")
	v, err = b.Execute(ctx, in)
	require.NoError(t, err)
	require.Equal(t, 7, v.AccountSnapshot.UserID)
	require.Equal(t, "7", v.AccountSnapshot.BalanceU)
	require.Len(t, v.AccountSnapshot.Requests, 5)
	for i, d := range v.AccountSnapshot.Requests {
		require.Equal(t, fmt.Sprint("own-", i), d.RequestID)
	}
	gen := v.BindingGeneration
	require.NotEmpty(t, gen)
	_, err = b.UpdateBinding(ctx, 7, BindingInput{Action: "unbind", IdempotencyKey: "unlink-gray"})
	require.NoError(t, err)
	bindTestUser(t, b, 8, 41, "account-two")
	v, err = b.Execute(ctx, in)
	require.NoError(t, err)
	require.NotEqual(t, gen, v.BindingGeneration)
	require.Equal(t, 8, v.AccountSnapshot.UserID)
	require.Equal(t, "8", v.AccountSnapshot.BalanceU)
	require.NoError(t, r.DB.Exec("UPDATE users SET status=2 WHERE id=8").Error)
	v, err = b.Execute(ctx, in)
	require.ErrorIs(t, err, ErrNotFound)
	require.Nil(t, v.AccountSnapshot)
	sourceReadOnly(t, r.DB)
	call := func(body string, seq int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, bridgeapi.Path, strings.NewReader(body))
		stamp, nonce := fmt.Sprint(b.now().Unix()), fmt.Sprintf("%032x", seq)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(bridgeapi.HeaderTimestamp, stamp)
		req.Header.Set(bridgeapi.HeaderNonce, nonce)
		req.Header.Set(bridgeapi.HeaderSignature, bridgeapi.Signature(b.cfg.Secret, stamp, nonce, http.MethodPost, bridgeapi.Path, []byte(body)))
		w := httptest.NewRecorder()
		b.ServeHTTP(w, req)
		return w
	}
	for i, tc := range []struct {
		action, fields, key string
		allowed             []string
	}{
		{"public_diagnose_request", `"request_id":"` + grayID + `"`, "public_diagnosis", []string{"model", "time", "settlement", "http_status"}},
		{"public_model_health", `"model":"zt-model"`, "public_health", []string{"model", "light", "summary", "escalate"}},
	} {
		body := `{"action":"` + tc.action + `",` + tc.fields + `}`
		w := call(body, 10+i)
		require.Equal(t, 200, w.Code)
		var envelope struct {
			Data map[string]map[string]json.RawMessage
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
		require.Len(t, envelope.Data, 1)
		require.Len(t, envelope.Data[tc.key], len(tc.allowed))
		for _, k := range tc.allowed {
			require.Contains(t, envelope.Data[tc.key], k)
		}
		require.Equal(t, 401, call(body, 10+i).Code)
		require.Equal(t, 400, call(strings.TrimSuffix(body, "}")+`,"token":""}`, 20+i).Code)
	}
	invalid := call(`{"action":"public_diagnose_request","request_id":"123"}`, 30)
	missing := call(`{"action":"public_diagnose_request","request_id":"`+grayHex+`"}`, 31)
	require.Equal(t, 404, invalid.Code)
	require.Equal(t, missing.Code, invalid.Code)
	require.Equal(t, missing.Body.String(), invalid.Body.String())
}

func TestGraySettledRequiresEvidenceAndPublishedModel(t *testing.T) {
	r := grayReader(t)
	sourceSettlement(t, r.DB, 7, grayID, "settled", "{}", true)
	check := func(want string) {
		t.Helper()
		v, err := r.PublicDiagnoseRequest(context.Background(), grayID)
		require.NoError(t, err)
		require.Equal(t, want, v.Settlement)
	}
	check("settled")
	require.NoError(t, r.DB.Exec("UPDATE ztapi_supplier_refund_charges SET original_ledger_id=0").Error)
	check("unknown")
	require.NoError(t, r.DB.Exec("UPDATE ztapi_request_settlements SET status='reserved'").Error)
	check("pending")
	require.NoError(t, r.DB.Exec("UPDATE ztapi_request_settlements SET public_model='zt-unpublished'").Error)
	v, err := r.PublicDiagnoseRequest(context.Background(), grayID)
	require.ErrorIs(t, err, ErrNotFound)
	require.Zero(t, v)
}

func TestGrayHealthIgnoresProbesAndAmbiguous403(t *testing.T) {
	r := grayReader(t)
	grayEvent(t, r, "candidate", 180, "failure", "upstream_auth", 403)
	grayEvent(t, r, "candidate-two", 179, "failure", "upstream_http_error", 500)
	grayEvent(t, r, "candidate-three", 178, "failure", "ambiguous_upstream_4xx", 403)
	read := func(want bool) {
		t.Helper()
		v, err := r.PublicModelHealth(context.Background(), "zt-model")
		require.NoError(t, err)
		require.Equal(t, want, v.Escalate)
	}
	read(false)
	for _, col := range []string{"source='probe'", "source='acceptance'", "source='real',stale_generation=1", "source='real',stale_generation=0,public_model='zt-other'"} {
		require.NoError(t, r.DB.Exec("UPDATE ztapi_health_events SET reason='upstream_model_permission', "+col+" WHERE request_id='candidate-three'").Error)
		read(false)
	}
	require.NoError(t, r.DB.Exec("UPDATE ztapi_health_events SET public_model='zt-model' WHERE request_id='candidate-three'").Error)
	read(true)
	r.Now = func() time.Time { return sourceTestNow.Add(time.Second) }
	read(false)
}

func TestGrayInvalidLookupsBudgetBeforeIO(t *testing.T) {
	r := grayReader(t)
	calls := 0
	r.HTTPClient.Transport = grayRoundTrip(func(*http.Request) (*http.Response, error) { calls++; return nil, errSourceUnavailable })
	ctx := context.Background()
	for i := 0; i < 60; i++ {
		_, err := r.PublicDiagnoseRequest(ctx, "123")
		require.ErrorIs(t, err, ErrNotFound)
	}
	_, err := r.PublicDiagnoseRequest(ctx, grayID)
	require.ErrorIs(t, err, ErrRateLimited)
	r.Now = func() time.Time { return sourceTestNow.Add(time.Minute - time.Nanosecond) }
	_, err = r.PublicDiagnoseRequest(ctx, grayID)
	require.ErrorIs(t, err, ErrRateLimited)
	require.Zero(t, calls)
	r.Now = func() time.Time { return sourceTestNow.Add(time.Minute) }
	v, err := r.PublicModelHealth(ctx, "zt-model")
	require.ErrorIs(t, err, errSourceUnavailable)
	require.Zero(t, v)
	require.Equal(t, 1, calls)
}

type grayRebindSource struct {
	*Reader
	afterRead func()
}

func (s *grayRebindSource) accountSnapshot(ctx context.Context, user int) (bridgeapi.AccountSnapshot, error) {
	v, err := s.Reader.accountSnapshot(ctx, user)
	s.afterRead()
	return v, err
}
func TestGrayRebindDuringSnapshotDiscardsPrivatePayload(t *testing.T) {
	b, _, _, _ := bindingHarness(t)
	r := grayReader(t)
	ctx := context.Background()
	for i := 7; i <= 8; i++ {
		sourceInsert(t, r.DB, "users", map[string]any{"id": i, "role": 1, "status": 1, "quota": -500000})
	}
	src := &grayRebindSource{Reader: r}
	b.source = src
	bindTestUser(t, b, 7, 41, "race-user-one")
	src.afterRead = func() {
		_, err := b.UpdateBinding(ctx, 7, BindingInput{Action: "unbind", IdempotencyKey: "race-unbind"})
		require.NoError(t, err)
		bindTestUser(t, b, 8, 41, "race-user-two")
	}
	in := bridgeapi.Request{Action: "private_account_snapshot", TelegramID: 41}
	v, err := b.Execute(ctx, in)
	require.ErrorIs(t, err, ErrNotFound)
	require.Zero(t, v)
	b.source = r
	v, err = b.Execute(ctx, in)
	require.NoError(t, err)
	require.Equal(t, "-1", v.AccountSnapshot.BalanceU)
	require.NoError(t, r.DB.Exec("UPDATE users SET quota=NULL WHERE id=8").Error)
	v, err = b.Execute(ctx, in)
	require.NoError(t, err)
	require.Empty(t, v.AccountSnapshot.BalanceU)
	require.NoError(t, r.DB.Exec("UPDATE users SET deleted_at=? WHERE id=8", sourceTestNow).Error)
	v, err = b.Execute(ctx, in)
	require.ErrorIs(t, err, ErrNotFound)
	require.Zero(t, v)
}
