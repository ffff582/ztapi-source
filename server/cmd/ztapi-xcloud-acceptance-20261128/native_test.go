package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestNativeOperatorScope(t *testing.T) {
	in := testInput()
	in.ReservationFile, in.ReservationSHA256 = filepath.Join(os.TempDir(), "proof"), strings.Repeat("b", 64)
	for _, tc := range []struct {
		source, group, probe string
		channel              int
		want                 bool
	}{
		{"claude-haiku-5-5", "claude-max", "nonstream", 4, true},
		{"claude-sonnet-5-5", "claude-max", "stream", 4, true},
		{"claude-fable-5-2", "claude-max", "invalid_key", 4, true},
		{"claude-opus-5-5", "claude-max", "stream", 4, false},
		{"claude-sonnet-5-5", "claude-kiro", "stream", 5, false},
		{"claude-sonnet-5-5", "claude-max", "both", 4, false},
		{"gpt-6.2-sol", "gpt-plus", "stream", 7, false},
	} {
		in.SourceModel, in.Group, in.ChannelID = tc.source, tc.group, tc.channel
		var fields map[string]any
		if err := common.Unmarshal(jsonBytes(t, in), &fields); err != nil {
			t.Fatal(err)
		}
		fields["native_probe"] = tc.probe
		raw := jsonBytes(t, fields)
		_, err := decodeInput(bytes.NewReader(raw), "verify-native")
		if (err == nil) != tc.want {
			t.Errorf("%+v: err=%v", tc, err)
		}
		if _, err := decodeInput(bytes.NewReader(raw), "verify-paid"); err == nil {
			t.Fatal("legacy attempt accepted a native operation")
		}
	}
}

func TestNativeReservationCannotCrossPosts(t *testing.T) {
	in := testInput()
	in.ReservationFile = filepath.Join(os.TempDir(), "proof")
	in.Group, in.ChannelID, in.SourceModel, in.NativeProbe = "claude-max", 4, "claude-fable-5-2", "stream"
	r := testReservation(in)
	for _, probe := range []string{"", "nonstream", "invalid_key", "stream"} {
		r.NativeProbe = probe
		if got := validateReservation(in, r, testNow); (got == nil) != (probe == "stream") {
			t.Fatalf("proof=%q err=%v", probe, got)
		}
	}
	in.NativeProbe = ""
	if validateReservation(in, r, testNow) == nil {
		t.Fatal("native proof was reusable on legacy verification")
	}
}

func nativeTestDB(t *testing.T, in acceptanceInput) *gorm.DB {
	t.Helper()
	db := testDB(t, in)
	var config model.ZTAPIModelConfig
	require.NoError(t, db.First(&config, in.Expected.ConfigID).Error)
	source, err := model.BuildZTAPIXcloudPriceSource20261128(config, in.Group, 1, "")
	require.NoError(t, err)
	source.ID, source.Version, source.CreatedAt = in.Expected.SourceID, 1, time.Now().Unix()
	require.NoError(t, db.Save(&source).Error)
	return db
}

func TestNativeOperatorFreshRouteOnly(t *testing.T) {
	in := testInput()
	in.SourceModel, in.ChannelID, in.Group = "claude-haiku-5-5", 4, "claude-max"
	db := nativeTestDB(t, in)
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old })
	calls := 0
	client := boundedClient(fixtureTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, "/v1/messages", req.URL.Path)
		require.Equal(t, "fixture-native-key", req.Header.Get("x-api-key"))
		h := make(http.Header)
		h.Set(common.RequestIdKey, "ledger-one")
		h.Set("Content-Type", "application/json")
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(`{"id":"msg-local","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"77"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0}}}`))}, nil
	}))
	probe := func(key string) (service.ZTAPIXcloudNativeClaudeEvidence, error) {
		return service.VerifyZTAPIXcloudNativeClaude20261129(context.Background(), client, 4, in.SourceModel, key, "nonstream")
	}
	ev, err := probe("fixture-native-key")
	require.NoError(t, err)
	require.True(t, ev.Complete)
	require.Equal(t, 1, calls)
	_, err = probe("production-key-never-change")
	require.Error(t, err)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 4).UpdateColumn("base_url", "https://elsewhere.invalid").Error)
	_, err = probe("fixture-native-key")
	require.Error(t, err)
	require.Equal(t, 1, calls, "invalid credential or changed route must fail before dispatch")
}

func TestNativeOperatorArchivesOnceWithoutLegacyVerification(t *testing.T) {
	dir := privateDir(t)
	in := testInput()
	in.SourceModel, in.ChannelID, in.Group, in.NativeProbe = "claude-fable-5-2", 4, "claude-max", "invalid_key"
	in.EvidenceDir, in.ReservationFile = filepath.Join(dir, "evidence"), filepath.Join(dir, "proof")
	proof := testReservation(in)
	proof.NativeProbe = in.NativeProbe
	proof.ReservedAt, proof.ExpiresAt = time.Now().Add(-time.Minute), time.Now().Add(time.Hour)
	b := jsonBytes(t, proof)
	digest := sha256.Sum256(b)
	in.ReservationSHA256 = hex.EncodeToString(digest[:])
	writePrivate(t, in.ReservationFile, b)
	keyPath := filepath.Join(dir, "key")
	writePrivate(t, keyPath, []byte("fixture-secret-key"))
	t.Setenv("XCLOUD_ACCEPTANCE_KEY_FILE", keyPath)
	t.Setenv("SQL_DSN", "fixture-secret-dsn")
	db := nativeTestDB(t, in)
	calls := 0
	h := hooks{Now: time.Now, OpenDB: func(string) (*gorm.DB, error) { return db, nil }, Client: boundedClient(fixtureTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, "ztapi-deliberately-invalid-credential", req.Header.Get("x-api-key"))
		h := make(http.Header)
		h.Set(common.RequestIdKey, "negative-one")
		h.Set("Content-Type", "application/json")
		return &http.Response{StatusCode: 401, Header: h, Body: io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"authentication_error","message":"do not archive"}}`))}, nil
	}))}
	var stdout bytes.Buffer
	require.Zero(t, run([]string{"--verify-native"}, bytes.NewReader(jsonBytes(t, in)), &stdout, h), stdout.String())
	raw, err := os.ReadFile(filepath.Join(in.EvidenceDir, "result.json"))
	require.NoError(t, err)
	var got outcome
	require.NoError(t, common.Unmarshal(raw, &got))
	require.Equal(t, "native_probe_observed_pending_ledger", got.State)
	require.Equal(t, "required", got.SupplierLedgerCheck)
	require.Zero(t, got.VerificationID)
	require.Empty(t, got.ProbeReceipts)
	require.NotNil(t, got.NativeMessages)
	require.True(t, got.NativeMessages.Complete)
	require.Equal(t, "negative-one", got.NativeMessages.RequestID)
	require.NotContains(t, string(raw), "do not archive")
	in.EvidenceDir = filepath.Join(dir, "second")
	require.NotZero(t, run([]string{"--verify-native"}, bytes.NewReader(jsonBytes(t, in)), io.Discard, h))
	require.Equal(t, 1, calls)
}
