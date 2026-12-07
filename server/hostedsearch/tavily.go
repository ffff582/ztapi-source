package hostedsearch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const (
	TavilySearchURL  = "https://api.tavily.com/search"
	TavilyExtractURL = "https://api.tavily.com/extract"
	tavilyTimeout    = 20 * time.Second
	tavilyMaxBody    = 2 << 20
)

var (
	errTavilyKey       = errors.New("tavily invalid API key")
	errTavilyQuery     = errors.New("tavily invalid search query or count")
	errTavilyTransport = errors.New("tavily request outcome unknown")
	errTavilyRejected  = errors.New("tavily request rejected")
	errTavilyStatus    = errors.New("tavily unexpected HTTP status; outcome unknown")
	errTavilySchema    = errors.New("tavily invalid response schema; outcome unknown")
	errTavilyBodyLimit = errors.New("tavily response exceeds 2 MiB; outcome unknown; hash covers received prefix")
	errTavilyRead      = errors.New("tavily response incomplete; outcome unknown; hash covers received bytes")
)

type tavilyProvider struct {
	apiKey string
	client *http.Client
}

func NewTavilyProvider(apiKey string, transport http.RoundTripper) (Provider, error) {
	if len(apiKey) == 0 || len(apiKey) > 4096 {
		return nil, errTavilyKey
	}
	for _, c := range apiKey {
		if c < '!' || c > '~' {
			return nil, errTavilyKey
		}
	}
	if transport == nil {
		transport = &http.Transport{
			Proxy:                  nil,
			DialContext:            (&net.Dialer{Timeout: tavilyTimeout, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:      true,
			DisableCompression:     true,
			MaxIdleConns:           10,
			IdleConnTimeout:        90 * time.Second,
			TLSHandshakeTimeout:    10 * time.Second,
			ResponseHeaderTimeout:  tavilyTimeout,
			ExpectContinueTimeout:  time.Second,
			MaxResponseHeaderBytes: 64 << 10,
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		}
	}
	return &tavilyProvider{
		apiKey: apiKey,
		client: &http.Client{
			Transport: transport,
			Timeout:   tavilyTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func (p *tavilyProvider) Search(ctx context.Context, query string, count int) (Result, error) {
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) < 1 || utf8.RuneCountInString(query) > 128 || strings.TrimSpace(query) == "" || count < 1 || count > 10 {
		return Result{Outcome: OutcomeRejected}, errTavilyQuery
	}
	result, raw, err := p.request(ctx, TavilySearchURL, struct {
		Query             string `json:"query"`
		MaxResults        int    `json:"max_results"`
		SearchDepth       string `json:"search_depth"`
		IncludeAnswer     bool   `json:"include_answer"`
		IncludeRawContent bool   `json:"include_raw_content"`
		IncludeImages     bool   `json:"include_images"`
	}{
		Query:             query,
		MaxResults:        count,
		SearchDepth:       "basic",
		IncludeAnswer:     false,
		IncludeRawContent: false,
		IncludeImages:     false,
	})
	if err != nil {
		return result, err
	}
	object, err := deepSeekResponseObject(raw)
	if err != nil {
		return result, errTavilySchema
	}
	if bodyReqID, ok := deepSeekResponseString(object, "request_id", false); ok && tavilySafeRequestID(bodyReqID) != "" {
		result.UpstreamRequestID = tavilySafeRequestID(bodyReqID)
	}
	var entries []map[string]json.RawMessage
	if common.Unmarshal(object["results"], &entries) != nil || entries == nil {
		return result, errTavilySchema
	}
	sources := make([]Source, 0, min(len(entries), count))
	for _, entry := range entries {
		if len(sources) >= count {
			break
		}
		title, titleOK := deepSeekResponseString(entry, "title", true)
		target, urlOK := deepSeekResponseString(entry, "url", true)
		summary, summaryOK := deepSeekResponseString(entry, "content", true)
		if !titleOK || !urlOK || !summaryOK {
			return result, errTavilySchema
		}
		if ValidatePublicURL(target) != nil {
			continue
		}
		sources = append(sources, Source{
			Title:   truncateUTF8Runes(title, 512),
			URL:     target,
			Summary: truncateUTF8Runes(summary, 4096),
		})
	}
	result.Sources = sources
	result.Outcome = OutcomeSucceeded
	if len(sources) == 0 {
		result.Outcome = OutcomeEmpty
	}
	return result, nil
}

func (p *tavilyProvider) Fetch(ctx context.Context, target string) (Result, error) {
	if err := ValidatePublicURL(target); err != nil {
		return Result{Outcome: OutcomeRejected}, err
	}
	result, raw, err := p.request(ctx, TavilyExtractURL, struct {
		URLs          []string `json:"urls"`
		ExtractDepth  string   `json:"extract_depth"`
		IncludeImages bool     `json:"include_images"`
		Format        string   `json:"format"`
	}{
		URLs:          []string{target},
		ExtractDepth:  "basic",
		IncludeImages: false,
		Format:        "markdown",
	})
	if err != nil {
		return result, err
	}
	object, err := deepSeekResponseObject(raw)
	if err != nil {
		return result, errTavilySchema
	}
	if bodyReqID, ok := deepSeekResponseString(object, "request_id", false); ok && tavilySafeRequestID(bodyReqID) != "" {
		result.UpstreamRequestID = tavilySafeRequestID(bodyReqID)
	}
	var entries []map[string]json.RawMessage
	if common.Unmarshal(object["results"], &entries) != nil || entries == nil {
		return result, errTavilySchema
	}
	if len(entries) == 0 {
		result.Outcome = OutcomeEmpty
		return result, nil
	}
	first := entries[0]
	content, contentOK := deepSeekResponseString(first, "raw_content", true)
	if !contentOK {
		// Fallback to "content" if Tavily ever aliases raw_content.
		content, contentOK = deepSeekResponseString(first, "content", true)
		if !contentOK {
			return result, errTavilySchema
		}
	}
	title, _ := deepSeekResponseString(first, "title", false)
	if strings.TrimSpace(title) == "" {
		title = deriveTavilyPageTitle(content, target)
	}
	content = truncateUTF8Runes(content, 64000)
	result.Title = truncateUTF8Runes(title, 512)
	result.Content = content
	result.Outcome = OutcomeSucceeded
	if strings.TrimSpace(content) == "" {
		result.Outcome = OutcomeEmpty
	}
	return result, nil
}

func (p *tavilyProvider) request(ctx context.Context, endpoint string, payload any) (Result, []byte, error) {
	result := Result{Outcome: OutcomeUnknown}
	if ctx == nil || ctx.Err() != nil || (endpoint != TavilySearchURL && endpoint != TavilyExtractURL) {
		return result, nil, errTavilyTransport
	}
	ctx, cancel := context.WithTimeout(ctx, tavilyTimeout)
	defer cancel()
	body, err := common.Marshal(payload)
	if err != nil {
		return result, nil, errTavilyTransport
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return result, nil, errTavilyTransport
	}
	req.Header.Set("Authorization", "Bearer "+p.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	response, err := p.client.Do(req)
	if err != nil {
		return result, nil, errTavilyTransport
	}
	defer response.Body.Close()
	result.HTTPStatus = response.StatusCode
	result.UpstreamRequestID = deepSeekRequestID(response.Header)
	raw, readErr := io.ReadAll(io.LimitReader(response.Body, tavilyMaxBody+1))
	hash := sha256.Sum256(raw)
	result.ResponseSHA256 = hex.EncodeToString(hash[:])
	if readErr != nil || ctx.Err() != nil {
		return result, nil, errTavilyRead
	}
	if len(raw) > tavilyMaxBody {
		return result, nil, errTavilyBodyLimit
	}
	if response.StatusCode >= 400 && response.StatusCode <= 499 && response.StatusCode != http.StatusRequestTimeout {
		result.Outcome = OutcomeRejected
		return result, nil, errTavilyRejected
	}
	if response.StatusCode != http.StatusOK {
		return result, nil, errTavilyStatus
	}
	return result, raw, nil
}

func truncateUTF8Runes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx]
		}
		count++
	}
	return s
}

func tavilySafeRequestID(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 128 {
		return ""
	}
	for _, c := range raw {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-' || c == ':') {
			return ""
		}
	}
	return raw
}

func deriveTavilyPageTitle(content, target string) string {
	for _, line := range strings.SplitN(content, "\n", 25) {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") {
			if heading := strings.TrimSpace(strings.TrimPrefix(trimmed, "# ")); heading != "" {
				return heading
			}
		}
	}
	if u, err := url.Parse(target); err == nil && u.Host != "" {
		return u.Host
	}
	return "Web Page"
}
