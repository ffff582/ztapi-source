package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const walletBody = `{"success":true,"data":{"unlimited_quota":false,"model_limits_enabled":true,"model_limits":{"gpt-6.1-terra":true,"gpt-6.2-astra":true,"gpt-6.2-sol":true},"expires_at":4102444800,"total_used":45,"total_available":55}}`

func TestWalletBracketsAndAuthenticates(t *testing.T) {
	for _, mode := range []string{"stable", "moving", "wrong scope", "unlimited", "missing counter", "other model"} {
		walletReads := 0
		client := readClient(transport(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/api/usage/token/":
				require.Equal(t, "Bearer "+testKey, r.Header.Get("Authorization"))
				walletReads++
				s := walletBody
				switch mode {
				case "moving":
					if walletReads == 2 {
						s = strings.Replace(s, "45", "46", 1)
					}
				case "wrong scope":
					s = strings.Replace(s, "gpt-6.2-astra", "unscoped", 1)
				case "unlimited":
					s = strings.Replace(s, "false", "true", 1)
				case "missing counter":
					s = strings.Replace(s, "total_used", "missing", 1)
				}
				return response(200, s), nil
			case "/api/status":
				return response(200, `{"data":{"quota_per_unit":500000}}`), nil
			case "/api/log/token":
				require.Equal(t, 1, walletReads)
				s := charge
				if mode == "other model" {
					s = strings.Replace(s, "gpt-6.1-terra", "unscoped", 1)
				}
				return response(200, envelope(s)), nil
			default:
				t.Fatal("unknown endpoint")
				return nil, nil
			}
		}))
		view, _, err := observe(context.Background(), client, testKey, basis())
		if mode == "stable" {
			require.NoError(t, err)
			require.Equal(t, 2, walletReads)
			require.Len(t, view.Rows, 1)
			require.EqualValues(t, 45, view.Wallet.Used)
		} else {
			require.Error(t, err)
		}
	}
}

func TestBaselineContinuityIsNecessaryNotSufficient(t *testing.T) {
	before := checkpoint{Binding: sum("same key and funding"), Wallet: wallet{Used: 100, Available: 90, Expires: 1000}, Rows: map[string]string{"old": "digest"}}
	next := checkpoint{Binding: before.Binding, Wallet: wallet{Used: 141, Available: 49, Expires: 1000}, Rows: map[string]string{"old": "digest", "new": "hash"}}
	facts := map[string]debit{"new": {cash: 41}}
	got, e := delta(before, next, facts)
	require.NoError(t, e)
	require.Len(t, got, 1)
	for _, mode := range []string{"key change", "expired key rotation", "old dropped", "changed old", "missing debit", "counter reset", "balance mismatch", "no amount"} {
		v := next
		v.Rows = map[string]string{"old": "digest", "new": "hash"}
		switch mode {
		case "key change":
			v.Binding = "changed"
		case "expired key rotation":
			v.Wallet.Expires++
		case "old dropped":
			delete(v.Rows, "old")
		case "changed old":
			v.Rows["old"] = "changed"
		case "missing debit":
			v.Wallet.Used++
			v.Wallet.Available--
		case "counter reset":
			v.Wallet.Used = 0
		case "balance mismatch":
			v.Wallet.Available++
		case "no amount":
			v.Rows["unknown"] = "hash"
		}
		_, e = delta(before, v, facts)
		require.Error(t, e)
	}
	path := filepath.Join(t.TempDir(), "baseline")
	require.NoError(t, saveBaseline(path, before, testKey))
	require.Error(t, saveBaseline(path, next, testKey))
	v, e := loadBaseline(path, testKey)
	require.NoError(t, e)
	require.Equal(t, before, v)
	_, e = loadBaseline(path, "other key")
	require.Error(t, e)
	raw, e := os.ReadFile(path)
	require.NoError(t, e)
	require.NotContains(t, string(raw), testKey)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(raw), "digest", "forged", 1)), 0600))
	_, e = loadBaseline(path, testKey)
	require.Error(t, e)
}
