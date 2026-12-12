package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

const zeroError = `{"id":8,"type":5,"request_id":"wire-1","model_name":"gpt-6.1-terra","group":"gpt-plus","created_at":19,"quota":0}`

func TestPollReviewedZeroChargeErrorReceipt(t *testing.T) {
	const zeroFailedStream = `{"id":7,"type":2,"request_id":"wire-1","model_name":"gpt-6.1-terra","group":"gpt-plus","created_at":20,"quota":0,"other":"{\"stream_status\":{\"end_reason\":\"eof\",\"response_status\":\"failed\",\"status\":\"error\"}}"}`
	const zeroNormalConsume = `{"id":7,"type":2,"request_id":"wire-1","model_name":"gpt-6.1-terra","group":"gpt-plus","created_at":20,"quota":0}`
	retry := strings.NewReplacer(`"id":7`, `"id":8`, `"created_at":20`, `"created_at":21`).Replace(zeroFailedStream)
	for _, tt := range []struct {
		name, rows             string
		pending                bool
		reviewed, lookupError  bool
		healthy, resultIsDebit bool
	}{
		{name: "reviewed zero error", rows: zeroError, reviewed: true, healthy: true},
		{name: "reviewed zero failed stream type 2", rows: zeroFailedStream, reviewed: true, healthy: true},
		{name: "unreviewed zero failed stream type 2", rows: zeroFailedStream},
		{name: "zero consume without error status fails closed", rows: zeroNormalConsume, reviewed: true},
		{name: "unreviewed zero error", rows: zeroError},
		{name: "pending explicit zero error", rows: zeroError, pending: true, healthy: true},
		{name: "pending zero error retries", rows: zeroError + "," + retry, pending: true, healthy: true},
		{name: "review lookup fails closed", rows: zeroError, lookupError: true},
		{name: "missing amount", rows: strings.Replace(zeroError, `,"quota":0`, ``, 1), reviewed: true},
		{name: "unrecognized kind", rows: strings.Replace(zeroError, `"type":5`, `"type":6`, 1), reviewed: true},
		{name: "wrong credential group", rows: strings.Replace(zeroError, `"gpt-plus"`, `"claude-max"`, 1), reviewed: true},
		{name: "reviewed zero error retries", rows: zeroError + "," + retry, reviewed: true, healthy: true},
		{name: "unreviewed zero error retries", rows: zeroError + "," + retry},
		{name: "retry review lookup fails closed", rows: zeroError + "," + retry, lookupError: true},
		{name: "retry missing amount", rows: zeroError + "," + strings.Replace(retry, `,"quota":0`, "", 1), reviewed: true},
		{name: "retry outside funding window", rows: zeroError + "," + strings.Replace(retry, `"created_at":21`, `"created_at":0`, 1), reviewed: true},
		{name: "retry wrong group", rows: zeroError + "," + strings.Replace(retry, `"gpt-plus"`, `"claude-max"`, 1), reviewed: true},
		{name: "retry wrong model", rows: zeroError + "," + strings.Replace(retry, `"gpt-6.1-terra"`, `"gpt-6.2-astra"`, 1), reviewed: true},
		{name: "retry ambiguous request ID", rows: zeroError + "," + strings.Replace(retry, `\"stream_status\"`, `\"request_id\":\"wire-other\",\"stream_status\"`, 1), reviewed: true},
		{name: "retry normal zero consume", rows: zeroError + "," + zeroNormalConsume, reviewed: true},
		{name: "late paid receipt just once", rows: zeroError + "," + charge, pending: true, healthy: true, resultIsDebit: true},
		{name: "late paid receipt before error row", rows: charge + "," + zeroError, reviewed: true, healthy: true, resultIsDebit: true},
		{name: "debit with unrelated zero consume", rows: charge + "," + zeroNormalConsume, pending: true},
		{name: "debit with wrong group error", rows: charge + "," + strings.Replace(zeroError, `"gpt-plus"`, `"claude-max"`, 1), pending: true},
		{name: "multiple paid receipts", rows: zeroError + "," + charge + "," + strings.Replace(charge, `"quota":41`, `"quota":42`, 1), pending: true},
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
				zeroErrorState: func(s string, ch int, cred, id string) (model.XcloudZeroErrorState, error) {
					require.Equal(t, terra, s)
					require.Equal(t, 7, ch)
					require.Equal(t, sum(testKey), cred)
					require.Equal(t, "wire-1", id)
					if tt.lookupError {
						return model.XcloudZeroErrorPending, errors.New("review read failed")
					}
					switch {
					case tt.reviewed:
						return model.XcloudZeroErrorReviewed, nil
					case tt.pending:
						return model.XcloudZeroErrorPending, nil
					default:
						return model.XcloudZeroErrorUnverified, nil
					}
				},
				record: func(f debit) error {
					require.Equal(t, makeDebit(basis(), "wire-1", terra, 20, 41), f)
					debits++
					return nil
				},
				observe: func(s string, _ int, _ string, _ time.Time) error {
					updated = updated || s == terra
					return nil
				},
			}
			dir := t.TempDir()
			out, err := pollVisible(context.Background(), client, testKey, basis(), dir, time.Unix(25, 0), ops)
			_, markerErr := os.Stat(filepath.Join(dir, sum(testKey)+"-"+terra+".blocked"))
			if tt.healthy {
				require.NoError(t, err)
				require.Empty(t, out.Blocked)
				require.Zero(t, out.Unresolved)
				require.ErrorIs(t, markerErr, os.ErrNotExist)
			} else {
				require.Error(t, err)
				require.Equal(t, []string{terra}, out.Blocked)
				require.Equal(t, 1, out.Unresolved)
				require.NoError(t, markerErr)
			}
			require.Equal(t, tt.healthy, updated)
			if tt.resultIsDebit {
				require.Equal(t, 1, debits)
			} else {
				require.Zero(t, debits)
			}
		})
	}
}
