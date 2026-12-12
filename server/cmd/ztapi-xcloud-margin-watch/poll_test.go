package main

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const terra = "gpt-6.1-terra"
const astra = "gpt-6.2-astra"
const sol = "gpt-6.2-sol"

func TestPollOnlyRegisteredWiresAndIsolatesRoute(t *testing.T) {
	known := map[string]string{"wire-1": terra, "wire-2": sol}
	solRow := strings.NewReplacer(terra, sol, "wire-1", "wire-2").Replace(charge)
	for _, tc := range []struct {
		name, row            string
		reject, seen, broken bool
	}{
		{"empty", "", false, false, false},
		{"shared history other model", strings.NewReplacer(terra, "unrelated", "wire-1", "history").Replace(charge), false, false, false},
		{"stale same model different wire", strings.NewReplacer("wire-1", "history", "20,", "1,").Replace(charge), false, false, false},
		{"registered", charge, false, true, false},
		{"two rows", charge + "," + charge, false, false, true},
		{"shadowed by unrelated model", charge + "," + strings.Replace(charge, terra, "unrelated", 1), false, false, true},
		{"registered wrong group", strings.Replace(charge, "gpt-plus", "other", 1), false, false, true},
		{"registered mislabeled", strings.Replace(charge, terra, astra, 1), false, false, true},
		{"registered revised", charge, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := tc.row
			if body != "" {
				body += ","
			}
			body += solRow
			client := readClient(transport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/api/status":
					return response(200, `{"data":{"quota_per_unit":500000}}`), nil
				case "/api/log/token":
					require.Equal(t, "Bearer "+testKey, r.Header.Get("Authorization"))
					return response(200, envelope(body)), nil
				default:
					t.Fatal("unexpected supplier operation")
					return nil, nil
				}
			}))
			now := time.Unix(25, 0).UTC()
			heart := map[string]bool{}
			recorded := map[string]bool{}
			ops := pollOps{
				match: func(s string, ch int, k, id string) (bool, error) {
					require.Equal(t, 7, ch)
					require.Equal(t, sum(testKey), k)
					return known[id] == s, nil
				},
				record: func(f debit) error {
					require.Equal(t, sum(testKey), f.credential)
					if f.source == terra && tc.reject {
						return errors.New("conflict")
					}
					recorded[f.source] = true
					return nil
				},
				observe: func(s string, ch int, k string, at time.Time) error {
					require.Equal(t, 7, ch)
					require.Equal(t, sum(testKey), k)
					require.Equal(t, now, at)
					heart[s] = true
					return nil
				},
			}
			dir := t.TempDir()
			_, e := pollVisible(context.Background(), client, testKey, basis(), dir, now, ops)
			require.Equal(t, tc.broken, e != nil)
			require.Equal(t, !tc.broken, heart[terra])
			require.True(t, heart[astra] && heart[sol])
			require.True(t, recorded[sol])
			require.Equal(t, tc.seen, recorded[terra])
			if tc.broken {
				clear(heart)
				body = solRow
				_, e = pollVisible(context.Background(), client, testKey, basis(), dir, now, ops)
				require.Error(t, e)
				require.False(t, heart[terra])
				require.True(t, heart[sol])
			}
		})
	}
}

func TestPollNoHeartbeatOnReadFailureOrExpiredBasis(t *testing.T) {
	n := 0
	client := readClient(transport(func(*http.Request) (*http.Response, error) { n++; return response(401, "private"), nil }))
	ops := pollOps{observe: func(string, int, string, time.Time) error { t.Fatal("false heartbeat"); return nil }}
	_, e := pollVisible(context.Background(), client, testKey, basis(), t.TempDir(), time.Unix(30, 0), ops)
	require.Error(t, e)
	require.Zero(t, n)
	_, e = pollVisible(context.Background(), client, testKey, basis(), t.TempDir(), time.Unix(20, 0), ops)
	require.Error(t, e)
	require.Equal(t, 1, n)
	require.NotContains(t, e.Error(), "private")
}

func TestPollSerializesSameKey(t *testing.T) {
	dir := t.TempDir()
	release, e := lockPoll(filepath.Join(dir, basis().KeySHA256+".lock"))
	require.NoError(t, e)
	defer release()
	c := readClient(transport(func(*http.Request) (*http.Response, error) { t.Fatal("concurrent poll read supplier"); return nil, nil }))
	_, e = pollVisible(context.Background(), c, testKey, basis(), dir, time.Unix(20, 0), pollOps{})
	require.Error(t, e)
}
