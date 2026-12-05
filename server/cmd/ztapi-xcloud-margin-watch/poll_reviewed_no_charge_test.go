package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPollReviewedZeroChargeErrorReceipt(t *testing.T) {
	const zeroError = `{"id":7,"type":5,"request_id":"wire-1","model_name":"gpt-6.1-terra","group":"gpt-plus","created_at":20,"quota":0}`
	const zeroFailedStream = `{"id":7,"type":2,"request_id":"wire-1","model_name":"gpt-6.1-terra","group":"gpt-plus","created_at":20,"quota":0,"other":"{\"stream_status\":{\"end_reason\":\"eof\",\"response_status\":\"failed\",\"status\":\"error\"}}"}`
	const zeroNormalConsume = `{"id":7,"type":2,"request_id":"wire-1","model_name":"gpt-6.1-terra","group":"gpt-plus","created_at":20,"quota":0}`
	for _, tt := range []struct {
		name, rows             string
		reviewed, lookupError  bool
		healthy, resultIsDebit bool
	}{
		{name: "reviewed zero error", rows: zeroError, reviewed: true, healthy: true},
		{name: "reviewed zero failed stream type 2", rows: zeroFailedStream, reviewed: true, healthy: true},
		{name: "unreviewed zero failed stream type 2", rows: zeroFailedStream},
		{name: "zero consume without error status fails closed", rows: zeroNormalConsume, reviewed: true},
		{name: "unreviewed zero error", rows: zeroError},
		{name: "review lookup fails closed", rows: zeroError, lookupError: true},
		{name: "missing amount", rows: strings.Replace(zeroError, `,"quota":0`, ``, 1), reviewed: true},
		{name: "unrecognized kind", rows: strings.Replace(zeroError, `"type":5`, `"type":6`, 1), reviewed: true},
		{name: "wrong credential group", rows: strings.Replace(zeroError, `"gpt-plus"`, `"claude-max"`, 1), reviewed: true},
		{name: "conflicting receipt", rows: zeroError + "," + charge, reviewed: true},
		{name: "positive debit after review", rows: charge, reviewed: true, healthy: true, resultIsDebit: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := readClient(transport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/status" {
					return response(200, `{"data":{"quota_per_unit":500000}}`), nil
				}
				require.Equal(t, "/api/log/token", r.URL.Path)
				return response(200, envelope(tt.rows)), nil
			}))
			var debits int
			var updated bool
			ops := pollOps{
				match: func(s string, ch int, cred, id string) (bool, error) {
					return s == terra && ch == 7 && cred == sum(testKey) && id == "wire-1", nil
				},
				reviewedNoCharge: func(s string, ch int, cred, id string) (bool, error) {
					require.Equal(t, terra, s)
					require.Equal(t, 7, ch)
					require.Equal(t, sum(testKey), cred)
					require.Equal(t, "wire-1", id)
					if tt.lookupError {
						return false, errors.New("review read failed")
					}
					return tt.reviewed, nil
				},
				record: func(f debit) error {
					require.Positive(t, f.cash)
					debits++
					return nil
				},
				observe: func(s string, _ int, _ string, _ time.Time) error {
					updated = updated || s == terra
					return nil
				},
			}
			out, err := pollVisible(context.Background(), client, testKey, basis(), t.TempDir(), time.Unix(25, 0), ops)
			if tt.healthy {
				require.NoError(t, err)
				require.Empty(t, out.Blocked)
			} else {
				require.Error(t, err)
				require.Equal(t, []string{terra}, out.Blocked)
			}
			require.Equal(t, tt.healthy, updated)
			require.Equal(t, tt.resultIsDebit, debits == 1)
		})
	}
}
