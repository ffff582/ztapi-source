package service

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/tidwall/gjson"
)

const nativeClaudeOrigin = "https://www.xcloudtoken.com"

var errNativeClaude = errors.New("native Messages evidence incomplete")

// One upstream POST, not a platform/SDK verification record or a supplier debit.
type ZTAPIXcloudNativeClaudeEvidence struct {
	StatusCode   int               `json:"status_code"`
	RequestID    string            `json:"x_oneapi_request_id,omitempty"`
	Category     string            `json:"category"`
	MessageStart bool              `json:"message_start"`
	MessageDelta bool              `json:"message_delta"`
	MessageStop  bool              `json:"message_stop"`
	Usage        nativeClaudeUsage `json:"usage"`
	Complete     bool              `json:"complete"`
}

type nativeClaudeUsage struct {
	Input    *int64                `json:"input_tokens,omitempty"`
	Output   *int64                `json:"output_tokens,omitempty"`
	Read     *int64                `json:"cache_read_input_tokens,omitempty"`
	Write    *int64                `json:"cache_creation_input_tokens,omitempty"`
	Creation *nativeClaudeCreation `json:"cache_creation,omitempty"`
}
type nativeClaudeCreation struct {
	Five *int64 `json:"ephemeral_5m_input_tokens,omitempty"`
	Hour *int64 `json:"ephemeral_1h_input_tokens,omitempty"`
}

func (u *nativeClaudeUsage) merge(frame gjson.Result) bool {
	if !frame.IsObject() {
		return false
	}
	valid := true
	merge := func(parent gjson.Result, name string, dst **int64) {
		v := parent.Get(name)
		if !v.Exists() {
			return
		}
		n, err := strconv.ParseInt(v.Raw, 10, 64)
		if v.Type != gjson.Number || err != nil || n < 0 || n > math.MaxInt64/8 || (*dst != nil && n < **dst) {
			valid = false
			return
		}
		*dst = &n
	}
	merge(frame, "input_tokens", &u.Input)
	merge(frame, "output_tokens", &u.Output)
	merge(frame, "cache_read_input_tokens", &u.Read)
	merge(frame, "cache_creation_input_tokens", &u.Write)
	if c := frame.Get("cache_creation"); c.Exists() {
		if !c.IsObject() {
			return false
		}
		if u.Creation == nil {
			u.Creation = &nativeClaudeCreation{}
		}
		merge(c, "ephemeral_5m_input_tokens", &u.Creation.Five)
		merge(c, "ephemeral_1h_input_tokens", &u.Creation.Hour)
	}
	return valid
}
func (u nativeClaudeUsage) complete() bool {
	return u.Input != nil && u.Output != nil && *u.Output > 0 && u.Read != nil && u.Write != nil &&
		*u.Input+*u.Read+*u.Write > 0 && u.Creation != nil && u.Creation.Five != nil && u.Creation.Hour != nil &&
		*u.Creation.Five+*u.Creation.Hour == *u.Write
}

func nativeObject(raw []byte) (gjson.Result, bool) {
	if !utf8.Valid(raw) || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil {
		return gjson.Result{}, false
	}
	v := gjson.ParseBytes(raw)
	return v, v.IsObject()
}
func nativeMessageIdentity(m gjson.Result, source string) bool {
	return m.Get("type").Str == "message" && m.Get("model").Str == source && m.Get("role").Str == "assistant" &&
		m.Get("id").Str != "" && m.Get("content").IsArray() && !m.Get("error").Exists()
}

func (e *ZTAPIXcloudNativeClaudeEvidence) message(raw []byte, source string) bool {
	m, ok := nativeObject(raw)
	if !ok || m.Get("type").Str != "message" {
		return false
	}
	valid := e.Usage.merge(m.Get("usage"))
	if !valid || !nativeMessageIdentity(m, source) || m.Get("stop_reason").Str != "end_turn" {
		return false
	}
	var answer strings.Builder
	for _, b := range m.Get("content").Array() {
		if b.Get("type").Str != "text" || b.Get("text").Type != gjson.String {
			return false
		}
		answer.WriteString(b.Get("text").Str)
	}
	return strings.TrimSpace(answer.String()) == "77"
}

// Only delimited, named SSE events are SDK-visible evidence. A truncated stream
// retains counters from observed frames but can never supply a synthetic stop.
func (e *ZTAPIXcloudNativeClaudeEvidence) stream(raw []byte, source string) bool {
	var answer strings.Builder
	open, nextIndex := false, 0
	frame := func(event string, data []byte, delivered bool) bool {
		v, ok := nativeObject(data)
		if !ok || e.MessageStop || event != v.Get("type").Str {
			return false
		}
		// A complete provider JSON snapshot can survive loss of its SSE delimiter.
		// Keep those counters for reconciliation without committing an SDK event.
		usageOK := true
		switch event {
		case "message_start":
			if !e.MessageStart && nativeMessageIdentity(v.Get("message"), source) {
				usageOK = e.Usage.merge(v.Get("message.usage"))
			}
		case "message_delta":
			if e.MessageStart {
				usageOK = e.Usage.merge(v.Get("usage"))
			}
		}
		if !delivered || !usageOK {
			return false
		}
		indexOK := v.Get("index").Raw == strconv.Itoa(nextIndex)
		switch event {
		case "ping":
			return true
		case "message_start":
			m := v.Get("message")
			if e.MessageStart || !nativeMessageIdentity(m, source) || len(m.Get("content").Array()) != 0 || m.Get("stop_reason").Type != gjson.Null {
				return false
			}
			e.MessageStart = true
			return e.Usage.Input != nil && e.Usage.Output != nil
		case "content_block_start":
			b := v.Get("content_block")
			if !e.MessageStart || e.MessageDelta || open || !indexOK || b.Get("type").Str != "text" || b.Get("text").Type != gjson.String {
				return false
			}
			open = true
			answer.WriteString(b.Get("text").Str)
		case "content_block_delta":
			if !open || !indexOK || v.Get("delta.type").Str != "text_delta" || v.Get("delta.text").Type != gjson.String {
				return false
			}
			answer.WriteString(v.Get("delta.text").Str)
		case "content_block_stop":
			if !open || !indexOK {
				return false
			}
			open = false
			nextIndex++
		case "message_delta":
			if !e.MessageStart || e.MessageDelta || open || nextIndex == 0 {
				return false
			}
			if !v.Get("usage.output_tokens").Exists() || v.Get("delta.stop_reason").Str != "end_turn" {
				return false
			}
			e.MessageDelta = true
		case "message_stop":
			if !e.MessageDelta {
				return false
			}
			e.MessageStop = true
		case "error":
			switch v.Get("error.type").Str {
			case "authentication_error":
				e.Category = "invalid_key"
			case "rate_limit_error":
				e.Category = "rate_limit"
			case "billing_error":
				e.Category = "insufficient_balance"
			}
			return false
		default:
			return false
		}
		return true
	}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), ztapiVerificationBodyLimit+2)
	var event string
	var data []string
	valid := true
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if event != "" || len(data) > 0 {
				if !frame(event, []byte(strings.Join(data, "\n")), true) {
					valid = false
				}
			}
			event, data = "", nil
			continue
		}
		name, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch name {
		case "event":
			if event != "" || value == "" {
				return false
			}
			event = value
		case "data":
			data = append(data, value)
		}
	}
	if event != "" || len(data) > 0 {
		frame(event, []byte(strings.Join(data, "\n")), false)
		return false
	}
	return valid && scanner.Err() == nil && e.MessageStop && strings.TrimSpace(answer.String()) == "77"
}

func ValidZTAPIXcloudNativeClaudeProbe(probe string) bool {
	return probe == "stream" || probe == "nonstream" || probe == "invalid_key"
}

// VerifyZTAPIXcloudNativeClaude20261129 is an operator-only single-POST probe.
// The caller owns the CAS lock, one-use reservation and external ledger check.
// It deliberately does not create/reuse a generic model verification row.
func VerifyZTAPIXcloudNativeClaude20261129(ctx context.Context, client *http.Client, channelID int, source, key, probe string) (ZTAPIXcloudNativeClaudeEvidence, error) {
	bad := ZTAPIXcloudNativeClaudeEvidence{Category: "configuration"}
	if ctx == nil || client == nil || model.DB == nil || !ValidZTAPIXcloudNativeClaudeProbe(probe) ||
		!model.ZTAPIXcloudNativeClaudeRoute20261129(source, channelID, nativeClaudeOrigin) {
		return bad, errNativeClaude
	}
	ch, err := model.GetChannelById(channelID, true)
	if err != nil || !ch.ZTAPIManaged || !model.ZTAPIXcloudNativeClaudeRoute20261129(source, channelID, ch.GetBaseURL()) {
		return bad, errNativeClaude
	}
	var config model.ZTAPIModelConfig
	if model.DB.WithContext(ctx).Where("source_model = ?", source).First(&config).Error != nil {
		return bad, errNativeClaude
	}
	temporary, err := ztapiXcloud20261128CredentialChannel(ctx, ch, config, key)
	if err != nil {
		return bad, errNativeClaude
	}
	return probeXcloudNativeClaude(ctx, client, source, temporary.Key, probe)
}

func probeXcloudNativeClaude(ctx context.Context, client *http.Client, source, key, probe string) (ZTAPIXcloudNativeClaudeEvidence, error) {
	e := ZTAPIXcloudNativeClaudeEvidence{Category: "configuration"}
	const invalid = "ztapi-deliberately-invalid-credential"
	if !ValidZTAPIXcloudNativeClaudeProbe(probe) || key == "" || key == invalid {
		return e, errNativeClaude
	}
	sent := key
	if probe == "invalid_key" {
		sent = invalid
	}
	body, err := common.Marshal(map[string]any{"model": source, "stream": probe == "stream", "max_tokens": 64,
		"messages": []map[string]string{{"role": "user", "content": "What is 35+42? Reply with only the integer answer."}}})
	if err != nil {
		return e, errNativeClaude
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, nativeClaudeOrigin+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return e, errNativeClaude
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("x-api-key", sent)
	one := *client
	one.Jar = nil
	one.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := one.Do(req)
	if err != nil {
		e.Category = classifyZTAPIVerificationFailure(0, err)
		return e, errNativeClaude
	}
	defer resp.Body.Close()
	e.StatusCode = resp.StatusCode
	if ids := resp.Header.Values(common.RequestIdKey); len(ids) == 1 {
		e.RequestID = ztapiProbeReceiptID20261128(ids[0], key)
		if strings.Contains(e.RequestID, invalid) {
			e.RequestID = ""
		}
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, ztapiVerificationBodyLimit+1))
	full := readErr == nil && len(raw) <= ztapiVerificationBodyLimit
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	e.Category = classifyZTAPIVerificationFailure(resp.StatusCode, readErr)
	if resp.StatusCode == http.StatusOK && readErr == nil {
		e.Category = "verification_incomplete"
	}
	if probe == "invalid_key" {
		if resp.StatusCode == http.StatusOK && kind == "application/json" {
			e.message(raw, source)
		}
		v, ok := nativeObject(raw)
		e.Complete = full && e.RequestID != "" && e.Category == "invalid_key" && kind == "application/json" && ok &&
			v.Get("type").Str == "error" && v.Get("error.type").Str == "authentication_error"
	} else {
		var valid bool
		if probe == "stream" && kind == "text/event-stream" {
			valid = e.stream(raw, source)
		}
		if probe == "nonstream" && kind == "application/json" {
			valid = e.message(raw, source)
		}
		e.Complete = full && resp.StatusCode == http.StatusOK && e.RequestID != "" && valid && e.Usage.complete()
		if e.Complete {
			e.Category = "native_response"
		}
	}
	if !e.Complete {
		return e, errNativeClaude
	}
	return e, nil
}
