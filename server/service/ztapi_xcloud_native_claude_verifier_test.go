package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const nativeSource = "claude-sonnet-5-5"
const nativeCounts = `{"input_tokens":16,"output_tokens":3,"cache_read_input_tokens":7,"cache_creation_input_tokens":5,"cache_creation":{"ephemeral_5m_input_tokens":2,"ephemeral_1h_input_tokens":3}}`
const nativeMessage = `{"type":"message","id":"msg_not_a_ledger_id","model":"claude-sonnet-5-5","role":"assistant","content":[{"type":"text","text":"77"}],"stop_reason":"end_turn","usage":` + nativeCounts + `}`

func nativeEvent(kind, fields string) string {
	return "event: " + kind + "\ndata: " + `{"type":"` + kind + `"` + fields + "}\n\n"
}
func nativeStreamFixture() string {
	start := strings.Replace(nativeMessage, `[{"type":"text","text":"77"}]`, `[]`, 1)
	start = strings.Replace(start, `"end_turn"`, "null", 1)
	start = strings.Replace(start, `"output_tokens":3`, `"output_tokens":1`, 1)
	return nativeEvent("message_start", `,"message":`+start) +
		nativeEvent("content_block_start", `,"index":0,"content_block":{"type":"text","text":""}`) +
		strings.Repeat(nativeEvent("content_block_delta", `,"index":0,"delta":{"type":"text_delta","text":"7"}`), 2) +
		nativeEvent("content_block_stop", `,"index":0`) +
		nativeEvent("message_delta", `,"delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}`) +
		nativeEvent("message_stop", "")
}

func nativeFixture(t *testing.T, probe string, status int, body, mime string, ids ...string) (ZTAPIXcloudNativeClaudeEvidence, error) {
	t.Helper()
	calls := 0
	c := &http.Client{Transport: ztapiVerifierRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, "https://www.xcloudtoken.com/v1/messages", req.URL.String())
		require.Equal(t, http.MethodPost, req.Method)
		key := "fixture-token"
		if probe == "invalid_key" {
			key = "ztapi-deliberately-invalid-credential"
		}
		require.Equal(t, key, req.Header.Get("x-api-key"))
		require.Empty(t, req.Header.Get("Authorization"))
		require.Equal(t, "2023-06-01", req.Header.Get("anthropic-version"))
		raw, e := io.ReadAll(req.Body)
		require.NoError(t, e)
		require.Equal(t, nativeSource, gjson.GetBytes(raw, "model").String())
		require.Equal(t, probe == "stream", gjson.GetBytes(raw, "stream").Bool())
		require.False(t, gjson.GetBytes(raw, "stream_options").Exists())
		require.Positive(t, gjson.GetBytes(raw, "max_tokens").Int())
		h := make(http.Header)
		for _, id := range ids {
			h.Add(common.RequestIdKey, id)
		}
		h.Set("X-Request-Id", "edge-not-ledger")
		h.Set("Location", "https://example.invalid/redirect")
		h.Set("Content-Type", mime)
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	e, err := probeXcloudNativeClaude(context.Background(), c, nativeSource, "fixture-token", probe)
	require.Equal(t, 1, calls)
	return e, err
}

func TestXcloudNativeClaudeWireEvidence(t *testing.T) {
	for _, stream := range []bool{false, true} {
		probe, body, mime := "nonstream", nativeMessage, "application/json"
		if stream {
			probe, body, mime = "stream", strings.ReplaceAll(nativeStreamFixture(), "\n", "\r\n"), "text/event-stream; charset=utf-8"
		}
		e, err := nativeFixture(t, probe, 200, body, mime, "req-native")
		require.NoError(t, err)
		require.Equal(t, "req-native", e.RequestID)
		require.True(t, e.Complete)
		require.Equal(t, stream, e.MessageStart && e.MessageDelta && e.MessageStop)
		raw, err := common.Marshal(e.Usage)
		require.NoError(t, err)
		require.JSONEq(t, nativeCounts, string(raw))
	}
}

func TestXcloudNativeClaudeRejectsFalseEvidence(t *testing.T) {
	s := nativeStreamFixture()
	for _, tc := range []struct {
		name, probe, body, mime string
		ids                     []string
	}{
		{"chat", "nonstream", ztapiVerifierChatSuccess, "application/json", []string{"req"}},
		{"chat_stream", "stream", ztapiVerifierChatStreamSuccess, "text/event-stream", []string{"req"}},
		{"edge_only", "nonstream", nativeMessage, "application/json", nil},
		{"unsafe_id", "nonstream", nativeMessage, "application/json", []string{"req-fixture-token"}},
		{"multiple_id", "nonstream", nativeMessage, "application/json", []string{"a", "b"}},
		{"wrong_sku", "nonstream", strings.ReplaceAll(nativeMessage, nativeSource, "unrelated"), "application/json", []string{"req"}},
		{"no_split", "nonstream", strings.Replace(nativeMessage, `,"ephemeral_1h_input_tokens":3`, "", 1), "application/json", []string{"req"}},
		{"bad_split", "nonstream", strings.Replace(nativeMessage, `"ephemeral_1h_input_tokens":3`, `"ephemeral_1h_input_tokens":2`, 1), "application/json", []string{"req"}},
		{"duplicate_count", "nonstream", strings.Replace(nativeMessage, `"output_tokens":3`, `"output_tokens":0,"output_tokens":3`, 1), "application/json", []string{"req"}},
		{"arbitrary_quantity", "nonstream", strings.Replace(nativeMessage, `"input_tokens":16`, `"input_tokens":1e100`, 1), "application/json", []string{"req"}},
		{"overflow", "nonstream", strings.Replace(nativeMessage, `"input_tokens":16`, `"input_tokens":9223372036854775807`, 1), "application/json", []string{"req"}},
		{"wrong_answer", "stream", strings.Replace(s, `"text":"7"`, `"text":"9"`, 1), "text/event-stream", []string{"req"}},
		{"missing_delta", "stream", strings.Replace(s, nativeEvent("message_delta", `,"delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}`), "", 1), "text/event-stream", []string{"req"}},
		{"uncommitted_stop", "stream", strings.TrimRight(s, "\n"), "text/event-stream", []string{"req"}},
		{"bad_index", "stream", strings.Replace(s, `"index":0`, `"index":2`, 1), "text/event-stream", []string{"req"}},
		{"late_error", "stream", s + nativeEvent("error", `,"error":{"type":"overloaded_error"}`), "text/event-stream", []string{"req"}},
		{"event_mismatch", "stream", strings.Replace(s, "event: message_start", "event: bogus", 1), "text/event-stream", []string{"req"}},
		{"counter_dropped", "stream", strings.Replace(s, `"usage":{"output_tokens":3}`, `"usage":{"input_tokens":0,"output_tokens":3}`, 1), "text/event-stream", []string{"req"}},
		{"not_sse", "stream", s, "application/json", []string{"req"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev, err := nativeFixture(t, tc.probe, 200, tc.body, tc.mime, tc.ids...)
			require.Error(t, err)
			require.False(t, ev.Complete)
			if len(tc.ids) != 1 || tc.name == "unsafe_id" {
				require.Empty(t, ev.RequestID)
			}
		})
	}
	e, err := nativeFixture(t, "stream", 200, strings.TrimSuffix(s, nativeEvent("message_stop", "")), "text/event-stream", "partial")
	require.Error(t, err)
	require.True(t, e.MessageStart && e.MessageDelta && !e.MessageStop)
	raw, err := common.Marshal(e.Usage)
	require.NoError(t, err)
	require.JSONEq(t, nativeCounts, string(raw))
}

func TestXcloudNativeClaudeErrorProtection(t *testing.T) {
	for _, tc := range []struct {
		code     int
		category string
	}{{401, "invalid_key"}, {403, "invalid_key"}, {402, "insufficient_balance"}, {429, "rate_limit"}, {307, "upstream_response"}} {
		e, err := nativeFixture(t, "nonstream", tc.code, `{"error":"do not archive me"}`, "application/json", "receipt")
		require.Error(t, err)
		require.Equal(t, tc.category, e.Category)
		require.Equal(t, "receipt", e.RequestID)
	}
	e, err := nativeFixture(t, "invalid_key", 401, `{"type":"error","error":{"type":"authentication_error"}}`, "application/json", "negative")
	require.NoError(t, err)
	require.True(t, e.Complete)
	require.Equal(t, "invalid_key", e.Category)
	for _, status := range []int{200, 403} {
		e, err = nativeFixture(t, "invalid_key", status, nativeMessage, "application/json", "wrong")
		require.Error(t, err)
		require.False(t, e.Complete)
	}
	client := &http.Client{Transport: ztapiVerifierRoundTripFunc(func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded })}
	e, err = probeXcloudNativeClaude(context.Background(), client, nativeSource, "fixture-token", "stream")
	require.Error(t, err)
	require.Equal(t, "timeout", e.Category)
	client.Transport = ztapiVerifierRoundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("unknown operation posted")
		return nil, errors.New("unreachable")
	})
	_, err = probeXcloudNativeClaude(context.Background(), client, nativeSource, "fixture-token", "both")
	require.Error(t, err)
}

func TestXcloudNativeClaudePartialCountersAndStreamError(t *testing.T) {
	s := strings.TrimSuffix(nativeStreamFixture(), nativeEvent("message_stop", ""))
	ev, err := nativeFixture(t, "stream", 200, strings.TrimRight(s, "\n"), "text/event-stream", "partial")
	require.Error(t, err)
	require.False(t, ev.MessageDelta, "unterminated event cannot be claimed as delivered")
	require.EqualValues(t, 3, *ev.Usage.Output, "do not lose the last provider counter at EOF")
	ev, err = nativeFixture(t, "stream", 200, s+nativeEvent("error", `,"error":{"type":"rate_limit_error","message":"private"}`), "text/event-stream", "partial")
	require.Error(t, err)
	require.Equal(t, "rate_limit", ev.Category)
	require.EqualValues(t, 3, *ev.Usage.Output)
	ev, err = nativeFixture(t, "invalid_key", 200, nativeMessage, "application/json", "unexpected")
	require.Error(t, err)
	require.NotNil(t, ev.Usage.Output, "unexpected acceptance of the sentinel must also be reconciled")
}
