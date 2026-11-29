package channel

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	base "github.com/QuantumNous/new-api/common"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type guardWireAdapter struct {
	Adaptor
	path string
}

func (a guardWireAdapter) GetRequestURL(*rc.RelayInfo) (string, error) {
	return "https://offline.invalid" + a.path, nil
}
func (a guardWireAdapter) SetupRequestHeader(_ *gin.Context, h *http.Header, _ *rc.RelayInfo) error {
	h.Set("Content-Type", "application/json")
	return nil
}

func TestTokenGuardFinalWirePriceOptions(t *testing.T) {
	service.InitHttpClient()
	client := service.GetHttpClient()
	orig := client.Transport
	t.Cleanup(func() { client.Transport = orig })
	global := model_setting.GetGlobalSettings()
	initial := global.PassThroughRequestEnabled
	t.Cleanup(func() { global.PassThroughRequestEnabled = initial })
	const input = `{"model":"claude-haiku-5-5","messages":[]}`
	for _, tc := range []struct {
		name, path, body, override, beta string
		stream, pass, legacy, ok         bool
		globalOnly, filterSelectors      bool
	}{
		{name: "ordinary absent", path: "/v1/chat/completions", body: input, ok: true},
		{name: "ordinary after normal filtering", path: "/v1/messages", body: `{"speed":"fast","service_tier":"auto","stream":true}`, stream: true, filterSelectors: true, ok: true},
		{name: "global passthrough alone", path: "/v1/messages", body: `{"speed":"fast","stream":true}`, stream: true, globalOnly: true, filterSelectors: true},
		{name: "channel passthrough alone", path: "/v1/responses", body: `{"service_tier":"priority"}`, pass: true, filterSelectors: true},
		{name: "field permission alone", path: "/v1/chat/completions", body: `{"service_tier":"priority"}`},
		{name: "override after removal", path: "/v1/messages", body: input, filterSelectors: true, override: "fast"},
		{name: "ordinary responses stream", path: "/v1/responses", body: `{"service_tier":"default","stream":true}`, stream: true, pass: true, ok: true},
		{name: "native ordinary", path: "/v1/messages?beta=true", body: `{"service_tier":"standard_only","speed":"standard","stream":true}`, stream: true, beta: "prompt-caching-2024-07-31", ok: true},
		{name: "customer text and tool schema", path: "/v1/messages", body: `{"metadata":{"speed":"fast"},"system":"service_tier: priority","tools":[{"input_schema":{"properties":{"speed":{}}}}]}`, ok: true},
		{name: "priority in raw body", path: "/v1/responses", body: `{"service_tier":"priority","stream":true}`, stream: true, pass: true},
		{name: "dynamic tier", path: "/v1/chat/completions", body: `{"service_tier":"auto"}`, pass: true},
		{name: "fast with channel passthrough", path: "/v1/messages", body: `{"speed":"fast"}`, pass: true},
		{name: "final override upgrade", path: "/v1/messages", body: input, override: "fast"},
		{name: "final override ordinary", path: "/v1/messages", body: input, override: "standard", ok: true},
		{name: "final header override", path: "/v1/messages", body: input, beta: "prompt-caching-2024-07-31, fast-mode-2026-02-01", stream: true},
		{name: "wrong selector type", path: "/v1/messages", body: `{"speed":null}`},
		{name: "ambiguous final option", path: "/v1/messages", body: `{"speed":"fast","sp\u0065ed":"standard"}`},
		{name: "regional pricing", path: "/v1/messages", body: `{"inference_geo":"us"}`},
		{name: "query override", path: "/v1/chat/completions?service_tier=priority", body: input},
		{name: "old snapshot same model unchanged", path: "/v1/messages", body: `{"price_policy":"xcloud_token_quota_guard_v1","speed":"fast"}`, beta: "fast-mode-2026-02-01", legacy: true, pass: true, ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			global.PassThroughRequestEnabled = tc.globalOnly
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/incoming", strings.NewReader(tc.body))
			i := &rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "claude-haiku-5-5"}, IsStream: tc.stream, DisablePing: true, ZTAPIPublicationSnapshot: &rc.ZTAPIPublicationSnapshot{SourceModel: "claude-haiku-5-5", PricePolicy: types.ZTAPITokenQuotaGuardPolicyV1}}
			if tc.legacy {
				i.ZTAPIPublicationSnapshot.PricePolicy = types.ZTAPIXcloudPricePolicy20261128
			}
			i.ChannelSetting.PassThroughBodyEnabled = tc.pass
			i.ChannelOtherSettings.AllowServiceTier, i.ChannelOtherSettings.AllowSpeed = !tc.filterSelectors, !tc.filterSelectors
			i.ChannelOtherSettings.AllowInferenceGeo = true
			payload, err := rc.RemoveDisabledFields([]byte(tc.body), i.ChannelOtherSettings, tc.pass)
			require.NoError(t, err)
			if tc.filterSelectors && !tc.globalOnly && !tc.pass {
				require.NotContains(t, string(payload), "fast")
				require.NotContains(t, string(payload), "service_tier")
			}
			if tc.override != "" {
				i.ParamOverride = map[string]any{"speed": tc.override}
				payload, err = rc.ApplyParamOverrideWithRelayInfo(payload, i)
				require.NoError(t, err)
			}
			if tc.beta != "" {
				i.HeadersOverride = map[string]any{"anthropic-beta": tc.beta}
			}
			calls := 0
			client.Transport = healthRoundTripper(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				calls++
				got, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Equal(t, payload, got)
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header)}, nil
			})
			resp, err := DoApiRequest(guardWireAdapter{path: tc.path}, c, i, strings.NewReader(string(payload)))
			if tc.ok {
				require.NoError(t, err)
				require.Equal(t, 1, calls)
				resp.Body.Close()
				return
			}
			require.Error(t, err)
			require.Zero(t, calls)
			require.Nil(t, resp)
			var api *types.NewAPIError
			require.ErrorAs(t, err, &api)
			require.True(t, types.IsSkipRetryError(api))
			require.Equal(t, http.StatusBadRequest, api.StatusCode)
		})
	}
}

func TestTokenGuardChecksActualReaderAndFinalHeaders(t *testing.T) {
	request := func(body string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", io.NopCloser(strings.NewReader(body)))
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(`{"speed":"standard"}`)), nil }
		return req
	}
	for _, body := range []string{`{"speed":"fast"}`, `{"SpEEd":"standard"}`, `{"speed":{"mode":"standard"}}`, `{}{}`, `[]`} {
		req := request(body)
		require.NotNil(t, validateTokenGuardWire(req))
		req.Body.Close()
	}
	req := request(`{"speed":"standard"}`)
	req.Header["anthropic-beta"] = []string{"prompt-caching-2024-07-31", "fast-mode-2026-02-01"}
	require.NotNil(t, validateTokenGuardWire(req))
	req.Body.Close()

	info := &rc.RelayInfo{ZTAPIPublicationSnapshot: &rc.ZTAPIPublicationSnapshot{PricePolicy: types.ZTAPITokenQuotaGuardPolicyV1}}
	conn, err := DoWssRequest(nil, nil, info, nil)
	require.Nil(t, conn)
	require.Error(t, err)
}

func TestTokenGuardDoesNotFollowUnvalidatedRedirect(t *testing.T) {
	service.InitHttpClient()
	client := service.GetHttpClient()
	orig := client.Transport
	t.Cleanup(func() { client.Transport = orig })
	calls := 0
	client.Transport = healthRoundTripper(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		calls++
		return &http.Response{StatusCode: http.StatusFound, Body: http.NoBody, Header: http.Header{"Location": []string{"https://other.invalid/v1/messages?speed=fast"}}, Request: r}, nil
	})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/incoming", nil)
	info := &rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{}, ZTAPIPublicationSnapshot: &rc.ZTAPIPublicationSnapshot{PricePolicy: types.ZTAPITokenQuotaGuardPolicyV1}}
	resp, err := DoApiRequest(guardWireAdapter{path: "/v1/messages"}, c, info, strings.NewReader(`{}`))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	require.Equal(t, 1, calls)
}

func TestTokenGuardReplaysDiskBodyWithoutRetainingPayload(t *testing.T) {
	dir := t.TempDir()
	cfg := base.GetDiskCacheConfig()
	defer base.SetDiskCacheConfig(cfg)
	base.SetDiskCacheConfig(base.DiskCacheConfig{Enabled: true, ThresholdMB: 1, MaxSizeMB: 32, Path: dir})
	count := func() int {
		entries, err := os.ReadDir(base.GetDiskCacheDir())
		require.NoError(t, err)
		return len(entries)
	}
	payload := `{"text":"` + strings.Repeat("a", 1<<20) + `","speed":"standard","stream":true}`
	info := &rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{}, IsStream: true, DisablePing: true, ZTAPIPublicationSnapshot: &rc.ZTAPIPublicationSnapshot{PricePolicy: types.ZTAPITokenQuotaGuardPolicyV1}}
	service.InitHttpClient()
	client := service.GetHttpClient()
	old := client.Transport
	t.Cleanup(func() { client.Transport = old })
	for _, borrow := range []bool{true, false} {
		var reader io.Reader
		var owner io.Closer
		if borrow {
			var err error
			reader, info.UpstreamRequestBodySize, owner, err = rc.NewOutboundJSONBody([]byte(payload))
			require.NoError(t, err)
			require.Equal(t, 1, count())
		} else {
			reader = io.LimitReader(strings.NewReader(payload), int64(len(payload)))
			info.UpstreamRequestBodySize = int64(len(payload))
		}
		client.Transport = healthRoundTripper(func(r *http.Request) (*http.Response, error) {
			view, ok := r.Body.(base.BodyStorage)
			require.True(t, ok, "wire reader must not retain a heap copy")
			require.True(t, view.IsDisk())
			require.Equal(t, 1, count(), "exactly one disk file while sending, including nonseekable bodies")
			require.EqualValues(t, len(payload), r.ContentLength)
			got, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.Equal(t, payload, string(got))
			require.NoError(t, r.Body.Close())
			if borrow {
				require.Equal(t, 1, count(), "transport close must not close caller storage")
			} else {
				require.Zero(t, count())
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: [DONE]\n\n"))}, nil
		})
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/incoming", nil)
		resp, err := DoApiRequest(guardWireAdapter{path: "/v1/messages"}, c, info, reader)
		require.NoError(t, err)
		out, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, "data: [DONE]\n\n", string(out))
		resp.Body.Close()
		if owner != nil {
			require.NoError(t, owner.Close())
		}
		require.Zero(t, count())
	}
	// Rejection after a nonseekable body has been spooled must unlink it before returning.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/incoming", nil)
	bad := strings.Replace(payload, "standard", "priority", 1)
	_, err := DoApiRequest(guardWireAdapter{path: "/v1/messages"}, c, info, io.LimitReader(strings.NewReader(bad), int64(len(bad))))
	require.Error(t, err)
	require.Zero(t, count())

	// A RoundTripper can return response headers before it finishes reading the upload.
	var upload io.ReadCloser
	client.Transport = healthRoundTripper(func(r *http.Request) (*http.Response, error) {
		upload = r.Body
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}, nil
	})
	resp, err := DoApiRequest(guardWireAdapter{path: "/v1/messages"}, c, info, io.LimitReader(strings.NewReader(payload), int64(len(payload))))
	require.NoError(t, err)
	require.Equal(t, 1, count())
	got, err := io.Copy(io.Discard, upload)
	require.NoError(t, err)
	require.EqualValues(t, len(payload), got)
	require.NoError(t, upload.Close())
	require.Zero(t, count())
	resp.Body.Close()
	info.UpstreamRequestBodySize++
	_, err = DoApiRequest(guardWireAdapter{path: "/v1/messages"}, c, info, io.LimitReader(strings.NewReader(payload), int64(len(payload))))
	require.Error(t, err)
	require.Zero(t, count())
}
