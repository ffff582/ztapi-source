package hostedsearch

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTavilyProviderSearchAndExtract(t *testing.T) {
	provider, err := NewTavilyProvider("tvly-unit-test-synthetic-key", roundTripFunc(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodPost, req.Method)
		require.Equal(t, "Bearer tvly-unit-test-synthetic-key", req.Header.Get("Authorization"))
		switch req.URL.String() {
		case TavilySearchURL:
			body := `{"query":"golang context","results":[{"title":"Go Context Docs","url":"https://pkg.go.dev/context","content":"Package context defines the Context type.","score":0.98},{"title":"Blocked Local","url":"http://127.0.0.1/admin","content":"skip private ip"}],"request_id":"tvly_req_search_01"}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		case TavilyExtractURL:
			body := `{"results":[{"url":"https://pkg.go.dev/context","raw_content":"# context package\n\nPackage context carries deadlines and cancellation signals."}],"failed_results":[],"request_id":"tvly_req_extract_02"}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		default:
			t.Fatalf("unexpected endpoint: %s", req.URL.String())
			return nil, nil
		}
	}))
	require.NoError(t, err)

	searchRes, err := provider.Search(context.Background(), "golang context", 5)
	require.NoError(t, err)
	require.Equal(t, OutcomeSucceeded, searchRes.Outcome)
	require.Equal(t, "tvly_req_search_01", searchRes.UpstreamRequestID)
	require.Len(t, searchRes.Sources, 1)
	require.Equal(t, "Go Context Docs", searchRes.Sources[0].Title)
	require.Equal(t, "https://pkg.go.dev/context", searchRes.Sources[0].URL)
	require.Equal(t, "Package context defines the Context type.", searchRes.Sources[0].Summary)

	fetchRes, err := provider.Fetch(context.Background(), "https://pkg.go.dev/context")
	require.NoError(t, err)
	require.Equal(t, OutcomeSucceeded, fetchRes.Outcome)
	require.Equal(t, "tvly_req_extract_02", fetchRes.UpstreamRequestID)
	require.Equal(t, "context package", fetchRes.Title)
	require.Contains(t, fetchRes.Content, "deadlines and cancellation signals")
}

func TestTavilyProviderExtractFailedResultIsZeroChargeEmpty(t *testing.T) {
	provider, err := NewTavilyProvider("tvly-unit-test-synthetic-key", roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := `{"results":[],"failed_results":[{"url":"https://example.com/404","error":"404 Not Found"}],"request_id":"tvly_req_empty_03"}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	}))
	require.NoError(t, err)
	res, err := provider.Fetch(context.Background(), "https://example.com/404")
	require.NoError(t, err)
	require.Equal(t, OutcomeEmpty, res.Outcome)
	require.Equal(t, "tvly_req_empty_03", res.UpstreamRequestID)
}

func TestTavilyProviderRejects4xxWithoutCharging(t *testing.T) {
	provider, err := NewTavilyProvider("tvly-unit-test-synthetic-key", roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 432,
			Header:     http.Header{"X-Request-Id": []string{"tvly_quota_432"}},
			Body:       io.NopCloser(strings.NewReader(`{"detail":{"error":"Plan limit exceeded"}}`)),
		}, nil
	}))
	require.NoError(t, err)
	res, err := provider.Search(context.Background(), "hello", 3)
	require.Error(t, err)
	require.Equal(t, OutcomeRejected, res.Outcome)
	require.Equal(t, 432, res.HTTPStatus)
}
