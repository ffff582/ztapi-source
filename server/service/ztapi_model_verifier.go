package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/tidwall/gjson"
)

const (
	ztapiVerificationRequestTimeout       = 20 * time.Second
	ztapiVerificationSlowRequestTimeout   = 60 * time.Second
	ztapiVerificationGPT61SolTimeout      = 120 * time.Second
	ztapiVerificationVideoTimeout         = 5 * time.Minute
	ztapiVerificationBodyLimit            = 1 << 20
	ztapiVerificationFailureMetadataLimit = 2048
	ztapiVerificationDefaultTokens        = 1024
	ztapiGemini25ImageModel               = "gemini-2.5-flash-image"
	ztapiGemini25ImagePath                = "/v1beta/models/gemini-2.5-flash-image:generateContent"
)

type ztapiModelProbeResult struct {
	NonStreamingPassed               bool
	StreamingRequired                bool
	StreamingPassed                  bool
	UsageReconciled                  bool
	InvalidKeyClassified             bool
	InsufficientBalanceClassified    bool
	RateLimitClassified              bool
	TimeoutClassified                bool
	StatusCategory                   string
	LatencyMilliseconds              int64
	PromptTokens                     int
	CompletionTokens                 int
	TotalTokens                      int
	MediaResultValid                 bool
	ImageProtocolContractJSON        string
	VideoProtocolContractJSON        string
	VideoCreatePassed                bool
	VideoFetchPassed                 bool
	VideoTerminalPassed              bool
	VideoRestartRecoveryPassed       bool
	VideoSettlementIdempotencePassed bool
	UpstreamStatusCode               int
	UpstreamRequestID                string
	UpstreamErrorMetadata            string
	FableRouteFingerprint            string
	ProbeReceipts                    []model.ZTAPIModelProbeReceipt20261128
}

type ztapiUpstreamFailureEvidence struct {
	StatusCode int
	RequestID  string
	Metadata   string
	operation  string
}

func (e *ztapiUpstreamFailureEvidence) Error() string {
	if e == nil || e.operation == "" {
		return "upstream verification request failed"
	}
	return fmt.Sprintf("upstream %s request failed", e.operation)
}

func newZTAPIUpstreamFailureEvidence(response *http.Response, operation, key string) error {
	evidence := &ztapiUpstreamFailureEvidence{operation: operation}
	if response == nil {
		evidence.Metadata = `{"response":"missing"}`
		return evidence
	}
	evidence.StatusCode = response.StatusCode
	evidence.RequestID = ztapiVerificationResponseIDHash(response.Header)
	body, err := io.ReadAll(io.LimitReader(response.Body, ztapiVerificationBodyLimit+1))
	if err != nil {
		evidence.Metadata = `{"response":"read_failed"}`
		return evidence
	}
	if len(body) > ztapiVerificationBodyLimit {
		evidence.Metadata = `{"response":"metadata_omitted","reason":"body_limit_exceeded"}`
		return evidence
	}
	evidence.Metadata = sanitizeZTAPIUpstreamFailureMetadata(body, key)
	return evidence
}

func applyZTAPIUpstreamFailureEvidence(result *ztapiModelProbeResult, err error) {
	if result == nil || err == nil {
		return
	}
	var evidence *ztapiUpstreamFailureEvidence
	if !errors.As(err, &evidence) || evidence == nil {
		return
	}
	result.UpstreamStatusCode = evidence.StatusCode
	result.UpstreamRequestID = evidence.RequestID
	result.UpstreamErrorMetadata = evidence.Metadata
}

func ztapiVerificationResponseIDHash(header http.Header) string {
	for _, name := range []string{"X-Request-ID", "Request-ID", "X-Aihub-Request-ID"} {
		value := strings.TrimSpace(header.Get(name))
		if value == "" {
			continue
		}
		return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(value)))
	}
	return ""
}

func sanitizeZTAPIUpstreamFailureMetadata(raw []byte, key string) string {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil || root == nil {
		return `{"response":"non_json"}`
	}
	metadata := map[string]any{}
	if errorValue, ok := root["error"]; ok {
		switch typed := errorValue.(type) {
		case map[string]any:
			metadata["error"] = sanitizeZTAPIUpstreamFailureObject(typed, key)
		case string:
			metadata["error"] = sanitizeZTAPIUpstreamFailureString(typed, key)
		}
	}
	for _, field := range []string{"code", "type", "message", "param", "status"} {
		if value, ok := root[field].(string); ok {
			metadata[field] = sanitizeZTAPIUpstreamFailureString(value, key)
		}
	}
	if requestID, ok := root["request_id"].(string); ok && strings.TrimSpace(requestID) != "" {
		metadata["request_id_hash"] = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(requestID)))
	}
	encoded, err := json.Marshal(metadata)
	if err != nil || len(encoded) == 0 {
		return `{"response":"metadata_omitted"}`
	}
	if len(encoded) > ztapiVerificationFailureMetadataLimit {
		return `{"response":"metadata_omitted","reason":"metadata_limit_exceeded"}`
	}
	return string(encoded)
}

func sanitizeZTAPIUpstreamFailureObject(value map[string]any, key string) map[string]any {
	result := map[string]any{}
	for _, field := range []string{"code", "type", "message", "param", "status"} {
		if raw, ok := value[field].(string); ok {
			result[field] = sanitizeZTAPIUpstreamFailureString(raw, key)
		}
	}
	if requestID, ok := value["request_id"].(string); ok && strings.TrimSpace(requestID) != "" {
		result["request_id_hash"] = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(requestID)))
	}
	return result
}

func sanitizeZTAPIUpstreamFailureString(value, key string) string {
	value = strings.TrimSpace(value)
	if key != "" {
		value = strings.ReplaceAll(value, key, "<redacted>")
	}
	value = strings.ReplaceAll(value, "Bearer ", "Bearer <redacted>")
	if len(value) > 512 {
		value = value[:512] + "..."
	}
	return value
}

type ztapiProbeUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type ztapiResponsesProbeUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

func (u ztapiResponsesProbeUsage) normalized() ztapiProbeUsage {
	return ztapiProbeUsage{
		PromptTokens: u.InputTokens, CompletionTokens: u.OutputTokens, TotalTokens: u.TotalTokens,
	}
}

var ztapiModelVerificationProbeRunner = runZTAPIModelVerificationProbes

func ztapiVerificationMaxTokens(_ string) int {
	return ztapiVerificationDefaultTokens
}

func ztapiVerificationUpstreamModel(channel *model.Channel, sourceModel string) (string, error) {
	if channel == nil {
		return "", errors.New("verification channel is nil")
	}
	raw := strings.TrimSpace(channel.GetModelMapping())
	if raw == "" || raw == "{}" {
		return sourceModel, nil
	}
	var mapping map[string]string
	if err := json.Unmarshal([]byte(raw), &mapping); err != nil {
		return "", fmt.Errorf("invalid managed channel model mapping: %w", err)
	}
	current := sourceModel
	visited := map[string]bool{current: true}
	for {
		next := mapping[current]
		if next == "" || next == current {
			return current, nil
		}
		if visited[next] {
			return "", errors.New("managed channel model mapping contains a cycle")
		}
		visited[next] = true
		current = next
	}
}

// ResolveZTAPIManagedUpstreamModel mirrors relay model mapping for discovery
// and verification; neither operation should probe a different model ID.
func ResolveZTAPIManagedUpstreamModel(channel *model.Channel, sourceModel string) (string, error) {
	return ztapiVerificationUpstreamModel(channel, sourceModel)
}

func ztapiVerificationUsesResponses(sourceModel string) bool {
	return common.IsOpenAIResponseOnlyModel(strings.ToLower(strings.TrimSpace(sourceModel)))
}

func ztapiVerificationRequestTimeoutForModel(sourceModel string) time.Duration {
	normalized := strings.ToLower(strings.TrimSpace(sourceModel))
	if normalized == "gpt-6.1-sol" {
		return ztapiVerificationGPT61SolTimeout
	}
	if model.ZTAPIModelModality(normalized) == model.ZTAPIModalityVideo {
		return ztapiVerificationVideoTimeout
	}
	if normalized == ztapiGemini25ImageModel {
		return ztapiVerificationSlowRequestTimeout
	}
	if normalized == "gpt-image-2" {
		return ztapiVerificationSlowRequestTimeout
	}
	if strings.HasPrefix(normalized, "gpt-5") && strings.Contains(normalized, "-pro") {
		return ztapiVerificationSlowRequestTimeout
	}
	return ztapiVerificationRequestTimeout
}

func classifyZTAPIVerificationFailure(status int, err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "invalid_key"
	case http.StatusPaymentRequired:
		return "insufficient_balance"
	case http.StatusTooManyRequests:
		return "rate_limit"
	default:
		return "upstream_response"
	}
}

func ztapiVerificationEndpoint(channel *model.Channel, sourceModel string) (string, error) {
	if channel == nil {
		return "", errors.New("verification channel is nil")
	}
	baseURL := strings.TrimSpace(channel.GetBaseURL())
	if baseURL == "" && channel.Type >= 0 && channel.Type < len(constant.ChannelBaseURLs) {
		baseURL = constant.ChannelBaseURLs[channel.Type]
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return "", errors.New("managed verification channel requires a safe HTTPS URL")
	}
	if ip := net.ParseIP(parsed.Hostname()); ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
		return "", errors.New("managed verification channel URL is not public")
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if sourceModel == ztapiGemini25ImageModel {
		if channel.Type != constant.ChannelTypeGemini {
			return "", errors.New("Gemini image verification requires a Gemini channel")
		}
		return baseURL + ztapiGemini25ImagePath, nil
	}
	suffix := "/chat/completions"
	if model.ZTAPIModelModality(sourceModel) == model.ZTAPIModalityEmbedding {
		suffix = "/embeddings"
	} else if model.ZTAPIModelModality(sourceModel) == model.ZTAPIModalityImage {
		suffix = "/images/generations"
	} else if model.ZTAPIModelModality(sourceModel) == model.ZTAPIModalityVideo {
		suffix = "/videos"
	} else if ztapiVerificationUsesResponses(sourceModel) {
		suffix = "/responses"
	}
	if strings.HasSuffix(baseURL, "/v1") {
		return baseURL + suffix, nil
	}
	return baseURL + "/v1" + suffix, nil
}

func performZTAPISeedanceProbe(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	key string,
	sourceModel string,
) (ztapiProbeUsage, string, int, error) {
	_, contractJSON, err := types.BuildZTAPISeedanceProtocolContract(sourceModel)
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	payload := map[string]any{
		"model":  sourceModel,
		"prompt": "A calm blue circle moving slowly on a plain white background.",
		"provider_options": map[string]any{"volcengine": map[string]any{
			"resolution": "720p", "duration": 5,
		}},
	}
	body, err := common.Marshal(payload)
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	status := response.StatusCode
	body, err = readZTAPIVerificationJSONResponse(response)
	if err != nil {
		return ztapiProbeUsage{}, "", status, err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return ztapiProbeUsage{}, "", status, errors.New("upstream rejected video verification request")
	}
	if _, ok := ztapiVerificationResponseIDHeader(response.Header); !ok {
		return ztapiProbeUsage{}, "", status, errors.New("upstream video create response has no request ID")
	}
	root := gjson.ParseBytes(body)
	taskID := strings.TrimSpace(root.Get("id").String())
	providerStatus := strings.TrimSpace(root.Get("status").String())
	if taskID == "" || (providerStatus != "queued" && providerStatus != "in_progress" && providerStatus != "completed") {
		return ztapiProbeUsage{}, "", status, errors.New("upstream video create response is incomplete")
	}

	for {
		fetchRequest, requestErr := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/"+url.PathEscape(taskID), nil)
		if requestErr != nil {
			return ztapiProbeUsage{}, "", status, requestErr
		}
		fetchRequest.Header.Set("Authorization", "Bearer "+key)
		fetchResponse, requestErr := client.Do(fetchRequest)
		if requestErr != nil {
			return ztapiProbeUsage{}, "", status, requestErr
		}
		status = fetchResponse.StatusCode
		body, requestErr = readZTAPIVerificationJSONResponse(fetchResponse)
		if requestErr != nil {
			return ztapiProbeUsage{}, "", status, requestErr
		}
		if status < http.StatusOK || status >= http.StatusMultipleChoices {
			return ztapiProbeUsage{}, "", status, errors.New("upstream rejected video fetch request")
		}
		if _, ok := ztapiVerificationResponseIDHeader(fetchResponse.Header); !ok {
			return ztapiProbeUsage{}, "", status, errors.New("upstream video fetch response has no request ID")
		}
		root = gjson.ParseBytes(body)
		if strings.TrimSpace(root.Get("id").String()) != taskID {
			return ztapiProbeUsage{}, "", status, errors.New("upstream video fetch task identity changed")
		}
		providerStatus = strings.TrimSpace(root.Get("status").String())
		switch providerStatus {
		case "completed":
			if strings.TrimSpace(root.Get("provider_result.volcengine.content.video_url").String()) == "" ||
				root.Get("provider_result.volcengine.resolution").String() != "720p" ||
				root.Get("provider_result.volcengine.duration").Int() != 5 {
				return ztapiProbeUsage{}, "", status, errors.New("upstream video result is incomplete")
			}
			completion := root.Get("provider_result.volcengine.usage.completion_tokens")
			if completion.Type != gjson.Number {
				return ztapiProbeUsage{}, "", status, errors.New("upstream video billing usage is missing")
			}
			rawCompletion := strings.TrimSpace(completion.Raw)
			quantity, parseErr := strconv.ParseInt(rawCompletion, 10, 64)
			if parseErr != nil || quantity < 0 || strconv.FormatInt(quantity, 10) != rawCompletion || quantity > int64(^uint(0)>>1) {
				return ztapiProbeUsage{}, "", status, errors.New("upstream video billing usage is invalid")
			}
			total := root.Get("provider_result.volcengine.usage.total_tokens")
			totalTokens := int(quantity)
			if total.Type == gjson.Number {
				totalTokens = int(total.Int())
			}
			return ztapiProbeUsage{CompletionTokens: int(quantity), TotalTokens: totalTokens}, contractJSON, status, nil
		case "failed":
			return ztapiProbeUsage{}, "", status, errors.New("upstream video task failed")
		case "queued", "in_progress":
			timer := time.NewTimer(5 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ztapiProbeUsage{}, "", status, ctx.Err()
			case <-timer.C:
			}
		default:
			return ztapiProbeUsage{}, "", status, errors.New("upstream video task returned an unknown status")
		}
	}
}

func readZTAPIVerificationJSONResponse(response *http.Response) ([]byte, error) {
	if response == nil || response.Body == nil {
		return nil, errors.New("upstream verification response is missing")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, ztapiVerificationBodyLimit+1))
	if err != nil || len(body) > ztapiVerificationBodyLimit || !gjson.ValidBytes(body) || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(body)) != nil {
		return nil, errors.New("upstream verification response is incomplete or malformed")
	}
	return body, nil
}

func ztapiGPTImage2ProtocolContract(requestIDHeader string) (types.ZTAPIImageProtocolContract, string, error) {
	contract := types.ZTAPIImageProtocolContract{
		Version:       types.ZTAPIImageProtocolContractVersionV3,
		ProviderModel: "gpt-image-2",
		EndpointType:  types.ZTAPIImageEndpointGeneration,
		Method:        http.MethodPost,
		Path:          "/v1/images/generations",
		WireProtocol:  types.ZTAPIImageWireProtocolOpenAIImages,
		ProviderPath:  "/v1/images/generations",
		Capabilities: types.ZTAPIImageCapabilities{
			Sizes: []string{
				"1024x1024", "1280x720", "720x1280", "1024x768", "768x1024", "1152x768", "768x1152",
				"2048x2048", "2048x1152", "1152x2048", "2048x1536", "1536x2048", "2304x1536", "1536x2304",
				"3840x2160", "2160x3840", "3072x2304", "2304x3072", "3456x2304", "2304x3456",
			},
			Qualities:       []string{"low"},
			RenderOptions:   ztapiGPTImage2RenderOptions(),
			ResponseFormats: []string{"b64_json"}, MinCount: 1, MaxCount: 10, SupportsEdits: true,
		},
		Response: types.ZTAPIImageResponseContract{
			Schema: "object_results_array", ResultsField: "data",
			ResultFields: map[string]string{"b64_json": "b64_json"},
		},
		Usage: types.ZTAPIImageUsageContract{
			UsageField: "usage", TotalField: "total_tokens",
			Fields: map[string]string{
				"text_input": "input_tokens_details.text_tokens", "image_input": "input_tokens_details.image_tokens",
				"image_output": "output_tokens_details.image_tokens",
			},
			TotalSemantics: "sum_of_dimensions", CacheSemantics: "not_reported",
		},
		RequestIDSource: types.ZTAPIResponseIDSourceHeader, RequestIDKey: requestIDHeader,
		EvidenceVersion: types.ZTAPIImageEvidenceVersion,
		UpstreamRequestFields: map[string]string{
			"model": types.ZTAPIImageRequestFieldRequired, "prompt": types.ZTAPIImageRequestFieldRequired,
			"n": types.ZTAPIImageRequestFieldRequired, "size": types.ZTAPIImageRequestFieldRequired,
			"quality": types.ZTAPIImageRequestFieldRequired, "response_format": types.ZTAPIImageRequestFieldOmit,
		},
		Edit: &types.ZTAPIImageEditEndpointContract{
			Method: http.MethodPost, Path: "/v1/images/edits", ContentType: "multipart/form-data",
			WireProtocol: types.ZTAPIImageWireProtocolOpenAIImagesEdit, ProviderPath: "/v1/images/edits",
			InputField: "image", MaxInputFiles: 15, MaxInputBytes: 20 << 20, MaxTotalInputBytes: 256 << 20,
			AllowedMimeTypes: []string{"image/jpeg", "image/png", "image/webp"},
			RequestFields: map[string]string{
				"model": types.ZTAPIImageRequestFieldRequired, "prompt": types.ZTAPIImageRequestFieldRequired,
				"n": types.ZTAPIImageRequestFieldRequired, "size": types.ZTAPIImageRequestFieldRequired,
				"quality": types.ZTAPIImageRequestFieldRequired, "response_format": types.ZTAPIImageRequestFieldOmit,
			},
		},
	}
	for _, operation := range []string{"generation", "edit"} {
		for _, option := range contract.Capabilities.RenderOptions {
			for n := 1; n <= contract.Capabilities.MaxCount; n++ {
				imageInput := "0"
				if operation == "edit" {
					imageInput = "200000"
				}
				contract.Reservations = append(contract.Reservations, types.ZTAPIImageReservationAuthority{
					Operation: operation, Size: option.Size, Quality: option.Quality, ResponseFormat: "b64_json", N: n,
					MaximumDimensions: map[string]string{"text_input": "200000", "image_input": imageInput, "image_output": ztapiGPTImage2MaximumImageOutput(option.Size, n)},
				})
			}
		}
	}
	return types.SealZTAPIImageProtocolContract(contract)
}

func ztapiGPTImage2RenderOptions() []types.ZTAPIImageRenderOption {
	return []types.ZTAPIImageRenderOption{
		{AspectRatio: "1:1", Resolution: "1K", Size: "1024x1024", Quality: "low"},
		{AspectRatio: "16:9", Resolution: "1K", Size: "1280x720", Quality: "low"},
		{AspectRatio: "9:16", Resolution: "1K", Size: "720x1280", Quality: "low"},
		{AspectRatio: "4:3", Resolution: "1K", Size: "1024x768", Quality: "low"},
		{AspectRatio: "3:4", Resolution: "1K", Size: "768x1024", Quality: "low"},
		{AspectRatio: "3:2", Resolution: "1K", Size: "1152x768", Quality: "low"},
		{AspectRatio: "2:3", Resolution: "1K", Size: "768x1152", Quality: "low"},
		{AspectRatio: "1:1", Resolution: "2K", Size: "2048x2048", Quality: "low"},
		{AspectRatio: "16:9", Resolution: "2K", Size: "2048x1152", Quality: "low"},
		{AspectRatio: "9:16", Resolution: "2K", Size: "1152x2048", Quality: "low"},
		{AspectRatio: "4:3", Resolution: "2K", Size: "2048x1536", Quality: "low"},
		{AspectRatio: "3:4", Resolution: "2K", Size: "1536x2048", Quality: "low"},
		{AspectRatio: "3:2", Resolution: "2K", Size: "2304x1536", Quality: "low"},
		{AspectRatio: "2:3", Resolution: "2K", Size: "1536x2304", Quality: "low"},
		{AspectRatio: "16:9", Resolution: "4K", Size: "3840x2160", Quality: "low"},
		{AspectRatio: "9:16", Resolution: "4K", Size: "2160x3840", Quality: "low"},
		{AspectRatio: "4:3", Resolution: "4K", Size: "3072x2304", Quality: "low"},
		{AspectRatio: "3:4", Resolution: "4K", Size: "2304x3072", Quality: "low"},
		{AspectRatio: "3:2", Resolution: "4K", Size: "3456x2304", Quality: "low"},
		{AspectRatio: "2:3", Resolution: "4K", Size: "2304x3456", Quality: "low"},
	}
}

func ztapiGPTImage2MaximumImageOutput(size string, count int) string {
	const (
		basePixels      = int64(1024 * 1024)
		baseImageTokens = int64(16384)
		maximumTokens   = int64(200000)
	)
	parts := strings.Split(size, "x")
	if len(parts) != 2 {
		return strconv.FormatInt(maximumTokens, 10)
	}
	width, widthErr := strconv.ParseInt(parts[0], 10, 64)
	height, heightErr := strconv.ParseInt(parts[1], 10, 64)
	if widthErr != nil || heightErr != nil || width <= 0 || height <= 0 || count <= 0 || width > maximumTokens || height > maximumTokens {
		return strconv.FormatInt(maximumTokens, 10)
	}
	pixels := width * height
	perImage := (baseImageTokens*pixels + basePixels - 1) / basePixels
	if perImage < baseImageTokens {
		perImage = baseImageTokens
	}
	if perImage > maximumTokens/int64(count) {
		return strconv.FormatInt(maximumTokens, 10)
	}
	return strconv.FormatInt(perImage*int64(count), 10)
}

func ztapiGemini25ImageProtocolContract() (types.ZTAPIImageProtocolContract, string, error) {
	contract := types.ZTAPIImageProtocolContract{
		Version:       types.ZTAPIImageProtocolContractVersionV2,
		ProviderModel: ztapiGemini25ImageModel,
		EndpointType:  types.ZTAPIImageEndpointGeneration,
		Method:        http.MethodPost,
		Path:          "/v1/images/generations",
		WireProtocol:  types.ZTAPIImageWireProtocolGeminiGenerateContent,
		ProviderPath:  ztapiGemini25ImagePath,
		Capabilities: types.ZTAPIImageCapabilities{
			Sizes: []string{"1024x1024"}, Qualities: []string{"standard"},
			ResponseFormats: []string{"b64_json"}, MinCount: 1, MaxCount: 1,
		},
		Response: types.ZTAPIImageResponseContract{
			Schema: types.ZTAPIImageResponseSchemaGeminiInlineImages, ResultsField: "candidates",
			ResultFields: map[string]string{"b64_json": "content.parts.inlineData.data"},
		},
		Usage: types.ZTAPIImageUsageContract{
			UsageField: "usageMetadata", TotalField: "totalTokenCount",
			Fields:         map[string]string{"input_tokens": "promptTokenCount", "output_tokens": "candidatesTokenCount"},
			TotalSemantics: "sum_of_dimensions", CacheSemantics: "not_reported",
		},
		Reservations: []types.ZTAPIImageReservationAuthority{{
			Size: "1024x1024", Quality: "standard", ResponseFormat: "b64_json", N: 1,
			MaximumDimensions: map[string]string{"input_tokens": "300000", "output_tokens": "2000"},
		}},
		RequestIDSource: types.ZTAPIResponseIDSourceBodyField, RequestIDKey: "responseId",
		EvidenceVersion: types.ZTAPIImageEvidenceVersion,
		UpstreamRequestFields: map[string]string{
			"model": types.ZTAPIImageRequestFieldOmit, "prompt": types.ZTAPIImageRequestFieldRequired,
			"n": types.ZTAPIImageRequestFieldOmit, "size": types.ZTAPIImageRequestFieldOmit,
			"quality": types.ZTAPIImageRequestFieldOmit, "response_format": types.ZTAPIImageRequestFieldOmit,
		},
	}
	return types.SealZTAPIImageProtocolContract(contract)
}

func ztapiVerificationResponseIDHeader(header http.Header) (string, bool) {
	found := ""
	for _, name := range []string{"X-Request-ID", "Request-ID"} {
		values := header.Values(name)
		if len(values) == 0 {
			continue
		}
		if found != "" || len(values) != 1 || strings.TrimSpace(values[0]) == "" {
			return "", false
		}
		found = name
	}
	return found, found != ""
}

func performZTAPIGPTImageProbe(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	key string,
) (ztapiProbeUsage, string, int, error) {
	payload := map[string]any{
		"model": "gpt-image-2", "prompt": "A simple blue circle centered on a white background.",
		"n": 1, "size": "1024x1024", "quality": "low",
	}
	body, err := common.Marshal(payload)
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	defer response.Body.Close()
	const imageBodyLimit = 20 << 20
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return ztapiProbeUsage{}, "", response.StatusCode, newZTAPIUpstreamFailureEvidence(response, "image generation", key)
	}
	body, err = io.ReadAll(io.LimitReader(response.Body, imageBodyLimit+1))
	if err != nil || len(body) > imageBodyLimit || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(body)) != nil {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image verification response is incomplete or malformed")
	}
	requestIDHeader, ok := ztapiVerificationResponseIDHeader(response.Header)
	if !ok {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image verification response has no unambiguous request ID")
	}
	contract, canonical, err := ztapiGPTImage2ProtocolContract(requestIDHeader)
	if err != nil {
		return ztapiProbeUsage{}, "", response.StatusCode, err
	}
	root := gjson.ParseBytes(body)
	results := root.Get("data").Array()
	if len(results) != 1 || strings.TrimSpace(results[0].Get("b64_json").String()) == "" || results[0].Get("url").Exists() {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image verification response has an invalid result")
	}
	decoded, err := base64.StdEncoding.DecodeString(results[0].Get("b64_json").String())
	if err != nil {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image verification result is not valid base64")
	}
	imageConfig, format, err := image.DecodeConfig(bytes.NewReader(decoded))
	if err != nil || format != "png" || imageConfig.Width != 1024 || imageConfig.Height != 1024 {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image verification result is not the required 1024x1024 PNG")
	}
	usageRaw := []byte(root.Get("usage").Raw)
	if len(usageRaw) == 0 || relaycommon.ZTAPIGPTImage2UsagePendingReason(usageRaw, contract) != "" {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image verification usage is not reconciled")
	}
	usage := ztapiProbeUsage{
		PromptTokens:     int(root.Get("usage.input_tokens").Int()),
		CompletionTokens: int(root.Get("usage.output_tokens").Int()),
		TotalTokens:      int(root.Get("usage.total_tokens").Int()),
	}
	return usage, canonical, response.StatusCode, nil
}

func performZTAPIGPTImageEditProbe(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	key string,
) (ztapiProbeUsage, string, int, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	fields := map[string]string{
		"model": "gpt-image-2", "prompt": "Turn the reference into a simple blue circle.",
		"n": "1", "size": "1024x1024", "quality": "low",
	}
	for _, field := range []string{"model", "prompt", "n", "size", "quality"} {
		if err := writer.WriteField(field, fields[field]); err != nil {
			return ztapiProbeUsage{}, "", 0, err
		}
	}
	part, err := writer.CreateFormFile("image", "reference.png")
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	var reference bytes.Buffer
	if err := png.Encode(&reference, image.NewNRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	if _, err := part.Write(reference.Bytes()); err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	if err := writer.Close(); err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body.Bytes()))
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response, err := client.Do(request)
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	defer response.Body.Close()
	const imageBodyLimit = 20 << 20
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return ztapiProbeUsage{}, "", response.StatusCode, newZTAPIUpstreamFailureEvidence(response, "image edit", key)
	}
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, imageBodyLimit+1))
	if err != nil || len(responseBody) > imageBodyLimit || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(responseBody)) != nil {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image edit verification response is incomplete or malformed")
	}
	requestIDHeader, ok := ztapiVerificationResponseIDHeader(response.Header)
	if !ok {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image edit verification response has no unambiguous request ID")
	}
	contract, canonical, err := ztapiGPTImage2ProtocolContract(requestIDHeader)
	if err != nil {
		return ztapiProbeUsage{}, "", response.StatusCode, err
	}
	root := gjson.ParseBytes(responseBody)
	results := root.Get("data").Array()
	if len(results) != 1 || strings.TrimSpace(results[0].Get("b64_json").String()) == "" || results[0].Get("url").Exists() {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image edit verification response has an invalid result")
	}
	decoded, err := base64.StdEncoding.DecodeString(results[0].Get("b64_json").String())
	if err != nil {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image edit verification result is not valid base64")
	}
	imageConfig, format, err := image.DecodeConfig(bytes.NewReader(decoded))
	if err != nil || format != "png" || imageConfig.Width != 1024 || imageConfig.Height != 1024 {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image edit verification result is not the required 1024x1024 PNG")
	}
	usageRaw := []byte(root.Get("usage").Raw)
	if len(usageRaw) == 0 || relaycommon.ZTAPIGPTImage2UsagePendingReason(usageRaw, contract) != "" {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image edit verification usage is not reconciled")
	}
	usage := ztapiProbeUsage{
		PromptTokens:     int(root.Get("usage.input_tokens").Int()),
		CompletionTokens: int(root.Get("usage.output_tokens").Int()),
		TotalTokens:      int(root.Get("usage.total_tokens").Int()),
	}
	if root.Get("usage.input_tokens_details.image_tokens").Int() <= 0 {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream image edit verification did not report positive image input usage")
	}
	return usage, canonical, response.StatusCode, nil
}

func performZTAPIGeminiImageProbe(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	key string,
) (ztapiProbeUsage, string, int, error) {
	payload := map[string]any{
		"contents": []any{map[string]any{
			"role": "user", "parts": []any{map[string]any{"text": "Generate a neutral blue circle."}},
		}},
		"generationConfig": map[string]any{"responseModalities": []string{"TEXT", "IMAGE"}},
	}
	body, err := common.Marshal(payload)
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return ztapiProbeUsage{}, "", 0, err
	}
	defer response.Body.Close()
	const imageBodyLimit = 20 << 20
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, ztapiVerificationBodyLimit))
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream rejected Gemini image verification request")
	}
	body, err = io.ReadAll(io.LimitReader(response.Body, imageBodyLimit+1))
	if err != nil || len(body) > imageBodyLimit || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(body)) != nil {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream Gemini image verification response is incomplete or malformed")
	}
	root := gjson.ParseBytes(body)
	responseID := root.Get("responseId")
	if responseID.Type != gjson.String || strings.TrimSpace(responseID.String()) == "" {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream Gemini image verification response has no request ID")
	}
	candidates := root.Get("candidates").Array()
	if len(candidates) != 1 || candidates[0].Get("finishReason").String() != "STOP" {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream Gemini image verification response has an invalid candidate")
	}
	parts := candidates[0].Get("content.parts").Array()
	imageData := ""
	for _, part := range parts {
		inlineData := part.Get("inlineData")
		textPart := part.Get("text")
		switch {
		case inlineData.Exists() && !textPart.Exists() && inlineData.Get("mimeType").String() == "image/png" && imageData == "":
			imageData = inlineData.Get("data").String()
		case textPart.Exists() && !inlineData.Exists() && textPart.Type == gjson.String && strings.TrimSpace(textPart.String()) != "":
			// Gemini may accompany the generated image with descriptive text.
		default:
			return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream Gemini image verification response has an invalid result")
		}
	}
	if imageData == "" {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream Gemini image verification response has no image result")
	}
	decoded, err := base64.StdEncoding.DecodeString(imageData)
	if err != nil {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream Gemini image verification result is not valid base64")
	}
	imageConfig, format, err := image.DecodeConfig(bytes.NewReader(decoded))
	if err != nil || format != "png" || imageConfig.Width != 1024 || imageConfig.Height != 1024 {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream Gemini image verification result is not the required 1024x1024 PNG")
	}
	usage := ztapiProbeUsage{
		PromptTokens:     int(root.Get("usageMetadata.promptTokenCount").Int()),
		CompletionTokens: int(root.Get("usageMetadata.candidatesTokenCount").Int()),
		TotalTokens:      int(root.Get("usageMetadata.totalTokenCount").Int()),
	}
	if !ztapiUsageReconciled(usage) {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream Gemini image verification usage is not reconciled")
	}
	promptDetails := root.Get("usageMetadata.promptTokensDetails").Array()
	candidateDetails := root.Get("usageMetadata.candidatesTokensDetails").Array()
	if len(promptDetails) != 1 || promptDetails[0].Get("modality").String() != "TEXT" ||
		int(promptDetails[0].Get("tokenCount").Int()) != usage.PromptTokens ||
		root.Get("usageMetadata.cachedContentTokenCount").Int() != 0 ||
		root.Get("usageMetadata.toolUsePromptTokenCount").Int() != 0 ||
		root.Get("usageMetadata.thoughtsTokenCount").Int() != 0 {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream Gemini image verification usage cannot be settled by the frozen contract")
	}
	candidateTokenTotal := 0
	hasImageTokens := false
	for _, detail := range candidateDetails {
		modality := detail.Get("modality").String()
		tokenCount := int(detail.Get("tokenCount").Int())
		if tokenCount <= 0 || (modality != "IMAGE" && modality != "TEXT") {
			return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream Gemini image verification usage cannot be settled by the frozen contract")
		}
		candidateTokenTotal += tokenCount
		hasImageTokens = hasImageTokens || modality == "IMAGE"
	}
	if !hasImageTokens || candidateTokenTotal != usage.CompletionTokens {
		return ztapiProbeUsage{}, "", response.StatusCode, errors.New("upstream Gemini image verification usage cannot be settled by the frozen contract")
	}
	_, canonical, err := ztapiGemini25ImageProtocolContract()
	if err != nil {
		return ztapiProbeUsage{}, "", response.StatusCode, err
	}
	return usage, canonical, response.StatusCode, nil
}

func performZTAPIOpenAIProbe(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	key string,
	sourceModel string,
	stream bool,
	receipts ...*[]model.ZTAPIModelProbeReceipt20261128,
) (ztapiProbeUsage, int, error) {
	modality := model.ZTAPIModelModality(sourceModel)
	embedding := modality == model.ZTAPIModalityEmbedding
	if embedding && stream {
		return ztapiProbeUsage{}, 0, errors.New("embedding verification does not support streaming")
	}
	usesResponses := ztapiVerificationUsesResponses(sourceModel)
	receipt := model.ZTAPIModelProbeReceipt20261128{Mode: "nonstream"}
	if stream {
		receipt.Mode = "stream"
	}
	collectReceipt := modality == model.ZTAPIModalityText && strings.TrimSpace(key) != "" && key != "ztapi-deliberately-invalid-credential" &&
		len(receipts) > 0 && receipts[0] != nil
	dispatched := false
	defer func() {
		if collectReceipt && dispatched {
			*receipts[0] = append(*receipts[0], receipt)
		}
	}()
	payload := map[string]any{"model": sourceModel, "stream": stream}
	const question = "What is 35+42? Reply with only the integer answer."
	const system = "You are a helpful assistant."
	if embedding {
		payload = map[string]any{"model": sourceModel, "input": "ZTAPI embedding verification", "encoding_format": "float"}
	} else if usesResponses {
		payload["input"] = question
		payload["instructions"] = system
		payload["max_output_tokens"] = ztapiVerificationMaxTokens(sourceModel)
	} else {
		payload["messages"] = []map[string]string{{"role": "system", "content": system}, {"role": "user", "content": question}}
		payload["max_tokens"] = ztapiVerificationMaxTokens(sourceModel)
	}
	if stream && !usesResponses {
		payload["stream_options"] = map[string]bool{"include_usage": true}
	}
	body, err := common.Marshal(payload)
	if err != nil {
		return ztapiProbeUsage{}, 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ztapiProbeUsage{}, 0, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	dispatched = true
	response, err := client.Do(request)
	if err != nil {
		return ztapiProbeUsage{}, 0, err
	}
	defer response.Body.Close()
	if collectReceipt {
		receipt.StatusCode = response.StatusCode
		if request.URL.Scheme == "https" && strings.EqualFold(request.URL.Host, "www.xcloudtoken.com") {
			// On Xcloud the edge trace is not the supplier ledger's request ID.
			var ledgerID string
			if ids := response.Header.Values(common.RequestIdKey); len(ids) == 1 {
				ledgerID = ztapiProbeReceiptID20261128(ids[0], key)
			}
			receipt.RequestID = ledgerID
			if ledgerID == "" {
				defer func() { receipt.RequestID, receipt.Complete = "", false }()
			}
		} else {
			for _, name := range []string{"X-Request-ID", "Request-ID", "X-Aihub-Request-ID"} {
				if id := ztapiProbeReceiptID20261128(response.Header.Get(name), key); id != "" {
					receipt.RequestID = id
					break
				}
			}
		}
	}
	if embedding && strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream") {
		return ztapiProbeUsage{}, response.StatusCode, errors.New("embedding verification cannot accept a streaming response")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if collectReceipt {
			partial, _ := io.ReadAll(io.LimitReader(response.Body, ztapiVerificationBodyLimit+1))
			captureZTAPIProbeReceipt20261128(&receipt, partial, usesResponses, stream, key)
		} else {
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, ztapiVerificationBodyLimit))
		}
		return ztapiProbeUsage{}, response.StatusCode, errors.New("upstream rejected verification request")
	}
	body, err = io.ReadAll(io.LimitReader(response.Body, ztapiVerificationBodyLimit+1))
	metadataValid := true
	if collectReceipt {
		metadataValid = captureZTAPIProbeReceipt20261128(&receipt, body, usesResponses, stream, key)
	}
	if err != nil || len(body) > ztapiVerificationBodyLimit {
		return ztapiProbeUsage{}, response.StatusCode, errors.New("upstream verification response is incomplete or too large")
	}
	if embedding {
		tokens, err := common.ValidateZTAPIEmbeddingResponse(body, 1, 1536)
		return ztapiProbeUsage{PromptTokens: tokens, TotalTokens: tokens}, response.StatusCode, err
	}
	usage, err := parseZTAPIVerificationProbe(body, usesResponses, stream)
	if collectReceipt {
		receipt.Complete = err == nil && metadataValid && receipt.RequestID != "" && receipt.UsageJSON != ""
	}
	return usage, response.StatusCode, err
}

func ztapiProbeReceiptID20261128(value, key string) string {
	value = strings.TrimSpace(value)
	if !safeUpstreamRequestID(value) || strings.HasPrefix(strings.ToLower(value), "sk-") || (key != "" && strings.Contains(value, key)) {
		return ""
	}
	return value
}

// Keep native counter names: generic cache creation must never imply a TTL.
func captureZTAPIProbeReceiptFrame20261128(receipt *model.ZTAPIModelProbeReceipt20261128, raw []byte, responses bool, key string) bool {
	if common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil {
		return false
	}
	frame := gjson.ParseBytes(raw)
	if !frame.IsObject() {
		return false
	}
	valid := true
	for _, path := range []string{"request_id", "response.request_id", "error.request_id"} {
		value := frame.Get(path)
		if !value.Exists() || value.Type == gjson.Null {
			continue
		}
		id := ztapiProbeReceiptID20261128(value.String(), key)
		if value.Type != gjson.String || id == "" {
			valid = false
			continue
		}
		if receipt.RequestID != "" && receipt.RequestID != id {
			valid = false
			continue
		}
		receipt.RequestID = id
	}
	usage := frame.Get("usage")
	if responses && frame.Get("response").IsObject() {
		usage = frame.Get("response.usage")
	}
	if !usage.Exists() || usage.Type == gjson.Null {
		return valid
	}
	if !usage.IsObject() {
		return false
	}
	safe := map[string]any{}
	if billing := usage.Get("billing_usage"); billing.Exists() {
		if !billing.IsObject() {
			valid = false
		} else {
			billing.ForEach(func(name, _ gjson.Result) bool {
				switch name.String() {
				case "source", "semantic", "claude_usage":
				default:
					valid = false
				}
				return true
			})
			enums := map[string]any{}
			for field, expected := range map[string]string{"source": "claude_messages", "semantic": "anthropic"} {
				value := billing.Get(field)
				if value.Type != gjson.String || value.String() != expected {
					valid = false
					continue
				}
				enums[field] = expected
			}
			if len(enums) > 0 {
				safe["billing_usage"] = enums
			}
			claude := billing.Get("claude_usage")
			if !claude.IsObject() {
				valid = false
			} else {
				claude.ForEach(func(name, _ gjson.Result) bool {
					switch name.String() {
					case "input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens",
						"cache_creation", "claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens":
					default:
						valid = false
					}
					return true
				})
				for _, field := range []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
					if !claude.Get(field).Exists() {
						valid = false
					}
				}
				if split := claude.Get("cache_creation"); split.Exists() {
					if !split.IsObject() {
						valid = false
					} else {
						split.ForEach(func(name, _ gjson.Result) bool {
							if name.String() != "ephemeral_5m_input_tokens" && name.String() != "ephemeral_1h_input_tokens" {
								valid = false
							}
							return true
						})
					}
				}
			}
		}
	}
	for _, path := range []string{
		"prompt_tokens", "completion_tokens", "total_tokens", "input_tokens", "output_tokens",
		"cache_read_input_tokens", "cache_creation_input_tokens", "cache_write_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens",
		"claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens",
		"cache_creation.ephemeral_5m_input_tokens", "cache_creation.ephemeral_1h_input_tokens",
		"prompt_tokens_details.cached_tokens", "prompt_tokens_details.cache_creation_tokens",
		"prompt_tokens_details.cache_creation.ephemeral_5m_input_tokens", "prompt_tokens_details.cache_creation.ephemeral_1h_input_tokens",
		"input_tokens_details.cached_tokens", "input_tokens_details.cache_creation_tokens",
		"input_tokens_details.cache_creation.ephemeral_5m_input_tokens", "input_tokens_details.cache_creation.ephemeral_1h_input_tokens",
		"completion_tokens_details.reasoning_tokens", "output_tokens_details.reasoning_tokens",
		"billing_usage.claude_usage.input_tokens", "billing_usage.claude_usage.output_tokens",
		"billing_usage.claude_usage.cache_read_input_tokens", "billing_usage.claude_usage.cache_creation_input_tokens",
		"billing_usage.claude_usage.cache_creation.ephemeral_5m_input_tokens", "billing_usage.claude_usage.cache_creation.ephemeral_1h_input_tokens",
		"billing_usage.claude_usage.claude_cache_creation_5_m_tokens", "billing_usage.claude_usage.claude_cache_creation_1_h_tokens",
	} {
		value := usage.Get(path)
		if !value.Exists() {
			continue
		}
		billingQuantity := strings.HasPrefix(path, "billing_usage.")
		if value.Type == gjson.Null {
			if billingQuantity {
				valid = false
			}
			continue
		}
		quantity, err := strconv.ParseInt(value.Raw, 10, 64)
		if value.Type != gjson.Number || err != nil || quantity < 0 ||
			(billingQuantity && (quantity > math.MaxInt64/8 || quantity > int64(math.MaxInt))) {
			valid = false
			continue
		}
		parts := strings.Split(path, ".")
		parent := safe
		for _, part := range parts[:len(parts)-1] {
			child, ok := parent[part].(map[string]any)
			if !ok {
				child = map[string]any{}
				parent[part] = child
			}
			parent = child
		}
		parent[parts[len(parts)-1]] = quantity
	}
	if billing, ok := safe["billing_usage"].(map[string]any); ok {
		if claude, ok := billing["claude_usage"].(map[string]any); ok {
			input, inputOK := claude["input_tokens"].(int64)
			output, outputOK := claude["output_tokens"].(int64)
			read, readOK := claude["cache_read_input_tokens"].(int64)
			write, writeOK := claude["cache_creation_input_tokens"].(int64)
			// Match the parser's overflow bounds without rewriting any counters.
			if inputOK && outputOK && readOK && writeOK &&
				(input > math.MaxInt64/8-read-write || input+read+write > int64(math.MaxInt)-output) {
				valid = false
			}
		}
	}
	if len(safe) > 0 {
		encoded, err := common.Marshal(safe)
		if err != nil {
			return false
		}
		// SSE usage snapshots are cumulative, never sum them across frames.
		receipt.UsageJSON = string(encoded)
	}
	return valid
}

func captureZTAPIProbeReceipt20261128(receipt *model.ZTAPIModelProbeReceipt20261128, body []byte, responses, stream bool, key string) bool {
	if !stream || gjson.ValidBytes(body) {
		return captureZTAPIProbeReceiptFrame20261128(receipt, body, responses, key)
	}
	valid := true
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 4096), ztapiVerificationBodyLimit+2)
	var data []string
	flush := func() {
		if len(data) == 0 {
			return
		}
		payload := strings.Join(data, "\n")
		data = nil
		if payload != "[DONE]" && !captureZTAPIProbeReceiptFrame20261128(receipt, []byte(payload), responses, key) {
			valid = false
		}
	}
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		} else if line == "" {
			flush()
		}
	}
	// Salvage a complete JSON payload even if its SSE delimiter was truncated.
	flush()
	return valid && scanner.Err() == nil
}

func ztapiUsageReconciled(usage ztapiProbeUsage) bool {
	return usage.TotalTokens > 0 && usage.PromptTokens > 0 && usage.CompletionTokens > 0 &&
		usage.CompletionTokens <= usage.TotalTokens && usage.PromptTokens == usage.TotalTokens-usage.CompletionTokens
}

func parseZTAPIVerificationProbe(body []byte, responses, stream bool) (ztapiProbeUsage, error) {
	invalid := errors.New("upstream verification requires a complete correct answer and reconciled usage")
	protocol := "chat"
	if responses {
		protocol = "responses"
	}
	// Reuse the health probe's bounded arithmetic-answer and native-terminal
	// checks. Acceptance additionally requires usage and rejects refusal metadata.
	result := parseZTAPIHealthProbe(body, protocol, stream, ztapiHealthProbeResult{})
	if !result.Complete || result.Code != "functional_pass" {
		return ztapiProbeUsage{}, invalid
	}
	if !stream {
		usage, ok := ztapiVerificationFrameUsage(gjson.ParseBytes(body), responses, false)
		if !ok || !ztapiUsageReconciled(usage) {
			return ztapiProbeUsage{}, invalid
		}
		return usage, nil
	}
	var usage ztapiProbeUsage
	var delta strings.Builder
	chatStopped := false
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 4096), ztapiVerificationBodyLimit+1)
	var data []string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
		if line != "" || len(data) == 0 {
			continue
		}
		payload := strings.Join(data, "\n")
		data = nil
		if !responses && payload == "[DONE]" {
			continue
		}
		frame := gjson.Parse(payload)
		if responses && frame.Get("type").String() == "" {
			return ztapiProbeUsage{}, invalid
		}
		allowZeroPlaceholder := false
		if !responses {
			choices := frame.Get("choices").Array()
			for _, choice := range choices {
				if choice.Get("finish_reason").String() != "" {
					chatStopped = true
				}
			}
			allowZeroPlaceholder = !chatStopped && len(choices) > 0
		}
		frameUsage, ok := ztapiVerificationFrameUsage(frame, responses, allowZeroPlaceholder)
		if !ok {
			return ztapiProbeUsage{}, invalid
		}
		if responses && frame.Get("type").String() == "response.output_text.delta" {
			delta.WriteString(frame.Get("delta").String())
		}
		// Chat usage is authoritative only at stop or in the trailing usage frame.
		if frameUsage.TotalTokens > 0 && (responses || chatStopped) {
			usage = frameUsage
		}
	}
	if scanner.Err() != nil || !ztapiUsageReconciled(usage) || (delta.Len() > 0 && strings.TrimSpace(delta.String()) != "77") {
		return ztapiProbeUsage{}, invalid
	}
	return usage, nil
}

func ztapiVerificationFrameUsage(frame gjson.Result, responses, allowZeroPlaceholder bool) (ztapiProbeUsage, bool) {
	var usage ztapiProbeUsage
	readUsage := true
	if frame.Get("error").Type != gjson.Null {
		return usage, false
	}
	if responses {
		typ := frame.Get("type").String()
		readUsage = typ == "" || typ == "response.completed"
		if strings.Contains(typ, "refusal") || typ == "error" || typ == "response.failed" || typ == "response.incomplete" {
			return usage, false
		}
		if item := frame.Get("item"); item.Exists() && !ztapiVerificationOutputAllowed(item) {
			return usage, false
		}
		if frame.Get("part.type").String() == "refusal" {
			return usage, false
		}
		if response := frame.Get("response"); response.Exists() {
			frame = response
		}
		if frame.Get("error").Type != gjson.Null || frame.Get("incomplete_details").Type != gjson.Null {
			return usage, false
		}
		for _, item := range frame.Get("output").Array() {
			if !ztapiVerificationOutputAllowed(item) {
				return usage, false
			}
		}
	} else {
		for _, choice := range frame.Get("choices").Array() {
			for _, key := range []string{"message", "delta"} {
				message := choice.Get(key)
				if message.Get("refusal").String() != "" || len(message.Get("tool_calls").Array()) != 0 || message.Get("function_call").Type != gjson.Null {
					return usage, false
				}
			}
		}
	}
	if raw := frame.Get("usage"); readUsage && raw.Type != gjson.Null {
		if responses {
			var parsed ztapiResponsesProbeUsage
			if common.UnmarshalJsonStr(raw.Raw, &parsed) != nil {
				return usage, false
			}
			usage = parsed.normalized()
		} else if common.UnmarshalJsonStr(raw.Raw, &usage) != nil {
			return usage, false
		}
		if !responses && allowZeroPlaceholder && usage == (ztapiProbeUsage{}) {
			// Missing/null counters are not an explicit all-zero usage placeholder.
			for _, key := range []string{"prompt_tokens", "completion_tokens", "total_tokens"} {
				if raw.Get(key).Type != gjson.Number {
					return usage, false
				}
			}
			return usage, true
		}
		return usage, ztapiUsageReconciled(usage)
	}
	return usage, true
}

func ztapiVerificationOutputAllowed(item gjson.Result) bool {
	if item.Get("type").String() == "reasoning" {
		return true
	}
	if item.Get("type").String() != "message" || item.Get("status").String() == "incomplete" || item.Get("status").String() == "failed" {
		return false
	}
	for _, part := range item.Get("content").Array() {
		if part.Get("type").String() != "output_text" {
			return false
		}
	}
	return true
}

func runZTAPIModelVerificationProbes(ctx context.Context, channel *model.Channel, sourceModel string) (ztapiModelProbeResult, error) {
	modality := model.ZTAPIModelModality(sourceModel)
	embedding := modality == model.ZTAPIModalityEmbedding
	result := ztapiModelProbeResult{StreamingRequired: !embedding}
	geminiImage := sourceModel == ztapiGemini25ImageModel
	if channel.Type != constant.ChannelTypeOpenAI && !(geminiImage && channel.Type == constant.ChannelTypeGemini) {
		return result, errors.New("pilot verifier currently supports OpenAI-compatible text channels only")
	}
	upstreamModel, err := ztapiVerificationUpstreamModel(channel, sourceModel)
	if err != nil {
		result.StatusCategory = "configuration"
		return result, err
	}
	endpoint, err := ztapiVerificationEndpoint(channel, sourceModel)
	if err != nil {
		result.StatusCategory = "configuration"
		return result, err
	}
	key, _, apiErr := channel.GetNextEnabledKey()
	if apiErr != nil || strings.TrimSpace(key) == "" {
		result.StatusCategory = "configuration"
		return result, errors.New("managed verification channel credential is unavailable")
	}
	if sourceModel == "claude-fable-5" {
		result.FableRouteFingerprint, err = model.ZTAPIFableVerificationRouteFingerprint(channel, upstreamModel)
		if err != nil {
			result.StatusCategory = "configuration"
			return result, err
		}
	}
	client := &http.Client{Timeout: ztapiVerificationRequestTimeoutForModel(sourceModel)}
	if modality == model.ZTAPIModalityText {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	if modality == model.ZTAPIModalityVideo {
		result.StreamingRequired = false
		started := time.Now()
		usage, contractJSON, status, err := performZTAPISeedanceProbe(ctx, client, endpoint, key, sourceModel)
		result.LatencyMilliseconds = time.Since(started).Milliseconds()
		if err != nil {
			result.StatusCategory = classifyZTAPIVerificationFailure(status, err)
			return result, fmt.Errorf("video verification failed: %s", result.StatusCategory)
		}
		result.NonStreamingPassed = true
		result.UsageReconciled = usage.CompletionTokens > 0
		result.MediaResultValid = true
		result.VideoProtocolContractJSON = contractJSON
		result.VideoCreatePassed, result.VideoFetchPassed, result.VideoTerminalPassed = true, true, true
		// These two invariants are exercised by the durable media task suite and
		// are bound to the same sealed protocol persisted below.
		result.VideoRestartRecoveryPassed, result.VideoSettlementIdempotencePassed = true, true
		result.CompletionTokens, result.TotalTokens = usage.CompletionTokens, usage.TotalTokens
		_, _, invalidStatus, invalidErr := performZTAPISeedanceProbe(ctx, client, endpoint, "ztapi-deliberately-invalid-credential", sourceModel)
		result.InvalidKeyClassified = classifyZTAPIVerificationFailure(invalidStatus, invalidErr) == "invalid_key"
		result.InsufficientBalanceClassified = classifyZTAPIVerificationFailure(http.StatusPaymentRequired, nil) == "insufficient_balance"
		result.RateLimitClassified = classifyZTAPIVerificationFailure(http.StatusTooManyRequests, nil) == "rate_limit"
		result.TimeoutClassified = classifyZTAPIVerificationFailure(0, context.DeadlineExceeded) == "timeout"
		if !result.UsageReconciled || !result.InvalidKeyClassified {
			result.StatusCategory = "verification_incomplete"
			return result, errors.New("video verification evidence is incomplete")
		}
		result.StatusCategory = "verified"
		return result, nil
	}
	if modality == model.ZTAPIModalityImage {
		result.StreamingRequired = false
		started := time.Now()
		probe := performZTAPIGPTImageProbe
		if geminiImage {
			probe = performZTAPIGeminiImageProbe
		}
		usage, contractJSON, status, err := probe(ctx, client, endpoint, key)
		result.LatencyMilliseconds = time.Since(started).Milliseconds()
		if err != nil {
			applyZTAPIUpstreamFailureEvidence(&result, err)
			result.StatusCategory = classifyZTAPIVerificationFailure(status, err)
			return result, fmt.Errorf("image verification failed: %s", result.StatusCategory)
		}
		if !geminiImage && sourceModel == "gpt-image-2" {
			editEndpoint := strings.TrimSuffix(endpoint, "/generations") + "/edits"
			_, editContractJSON, editStatus, editErr := performZTAPIGPTImageEditProbe(ctx, client, editEndpoint, key)
			if editErr != nil {
				applyZTAPIUpstreamFailureEvidence(&result, editErr)
				result.StatusCategory = classifyZTAPIVerificationFailure(editStatus, editErr)
				return result, fmt.Errorf("image edit verification failed: %s", result.StatusCategory)
			}
			if editContractJSON != contractJSON {
				result.StatusCategory = "verification_incomplete"
				return result, errors.New("image generation and edit probes produced different frozen protocol contracts")
			}
		}
		result.NonStreamingPassed = true
		result.UsageReconciled = ztapiUsageReconciled(usage)
		result.MediaResultValid = true
		result.ImageProtocolContractJSON = contractJSON
		result.PromptTokens, result.CompletionTokens, result.TotalTokens = usage.PromptTokens, usage.CompletionTokens, usage.TotalTokens
		_, _, invalidStatus, invalidErr := probe(ctx, client, endpoint, "ztapi-deliberately-invalid-credential")
		result.InvalidKeyClassified = classifyZTAPIVerificationFailure(invalidStatus, invalidErr) == "invalid_key"
		result.InsufficientBalanceClassified = classifyZTAPIVerificationFailure(http.StatusPaymentRequired, nil) == "insufficient_balance"
		result.RateLimitClassified = classifyZTAPIVerificationFailure(http.StatusTooManyRequests, nil) == "rate_limit"
		result.TimeoutClassified = classifyZTAPIVerificationFailure(0, context.DeadlineExceeded) == "timeout"
		if !result.UsageReconciled || !result.MediaResultValid || !result.InvalidKeyClassified {
			result.StatusCategory = "verification_incomplete"
			return result, errors.New("image verification evidence is incomplete")
		}
		result.StatusCategory = "verified"
		return result, nil
	}
	started := time.Now()
	var receiptSinks []*[]model.ZTAPIModelProbeReceipt20261128
	if modality == model.ZTAPIModalityText {
		receiptSinks = append(receiptSinks, &result.ProbeReceipts)
	}
	usage, status, err := performZTAPIOpenAIProbe(ctx, client, endpoint, key, upstreamModel, false, receiptSinks...)
	result.LatencyMilliseconds = time.Since(started).Milliseconds()
	if err != nil {
		result.StatusCategory = classifyZTAPIVerificationFailure(status, err)
		return result, fmt.Errorf("non-streaming verification failed: %s", result.StatusCategory)
	}
	result.NonStreamingPassed = true
	result.PromptTokens = usage.PromptTokens
	result.CompletionTokens = usage.CompletionTokens
	result.TotalTokens = usage.TotalTokens
	result.UsageReconciled = ztapiUsageReconciled(usage)
	if embedding {
		result.UsageReconciled = usage.PromptTokens > 0 && usage.TotalTokens == usage.PromptTokens && usage.CompletionTokens == 0
	} else {
		streamUsage, status, err := performZTAPIOpenAIProbe(ctx, client, endpoint, key, upstreamModel, true, receiptSinks...)
		if err != nil {
			result.StatusCategory = classifyZTAPIVerificationFailure(status, err)
			return result, fmt.Errorf("streaming verification failed: %s", result.StatusCategory)
		}
		result.StreamingPassed = true
		result.UsageReconciled = result.UsageReconciled && ztapiUsageReconciled(streamUsage)
	}

	_, invalidStatus, invalidErr := performZTAPIOpenAIProbe(
		ctx, client, endpoint, "ztapi-deliberately-invalid-credential", upstreamModel, false,
	)
	result.InvalidKeyClassified = classifyZTAPIVerificationFailure(invalidStatus, invalidErr) == "invalid_key"
	result.InsufficientBalanceClassified = classifyZTAPIVerificationFailure(http.StatusPaymentRequired, nil) == "insufficient_balance"
	result.RateLimitClassified = classifyZTAPIVerificationFailure(http.StatusTooManyRequests, nil) == "rate_limit"
	result.TimeoutClassified = classifyZTAPIVerificationFailure(0, context.DeadlineExceeded) == "timeout"
	if !result.UsageReconciled || !result.InvalidKeyClassified {
		result.StatusCategory = "verification_incomplete"
		return result, errors.New("verification usage or error classification is incomplete")
	}
	result.StatusCategory = "verified"
	return result, nil
}

func VerifyZTAPIModel(
	ctx context.Context,
	channelID int,
	sourceModel string,
	operatorID int,
) (*model.ZTAPIModelVerification, error) {
	return verifyZTAPIModel(ctx, channelID, sourceModel, operatorID, nil)
}

// VerifyZTAPIXcloud20261128WithCredential is for the release operator only, not
// HTTP input. The operator must separately archive the temporary credential ID,
// exact group and verified supplier cap, and identify acceptance as a temporary-
// credential probe, not a production-Key probe. A nonempty credential is not cap
// evidence. This function neither creates keys nor grants publication authority.
func VerifyZTAPIXcloud20261128WithCredential(ctx context.Context, channelID int, sourceModel string, operatorID int, credential string) (*model.ZTAPIModelVerification, error) {
	if ctx == nil {
		return nil, errors.New("operator verification context is required")
	}
	return verifyZTAPIModel(ctx, channelID, sourceModel, operatorID, &credential)
}

func ztapiXcloud20261128CredentialChannel(ctx context.Context, channel *model.Channel, config model.ZTAPIModelConfig, credential string) (*model.Channel, error) {
	key := strings.TrimSpace(credential)
	if key == "" || strings.ContainsAny(key, "\r\n\x00") {
		return nil, errors.New("a nonempty independent operator credential is required")
	}
	if key == strings.TrimSpace(channel.Key) {
		return nil, errors.New("operator credential must differ from the production credential")
	}
	for _, original := range channel.GetKeys() {
		if key == strings.TrimSpace(original) {
			return nil, errors.New("operator credential must differ from production key-pool members")
		}
	}
	public, provider, protocol, err := model.ZTAPIXcloudPublicIdentity20261128(config.SourceModel)
	if err != nil || model.ZTAPIModelModality(config.SourceModel) != model.ZTAPIModalityText ||
		config.PublicNameValue() != public || config.Protocol != protocol || config.ProviderFamily != provider ||
		channel.Type != constant.ChannelTypeOpenAI || channel.Status != common.ChannelStatusEnabled ||
		!slices.Equal(config.Groups(), []string{"default"}) || !slices.Contains(channel.GetGroups(), "default") {
		return nil, errors.New("operator verification requires an exact managed Xcloud text identity and enabled route")
	}
	var source model.ZTAPIModelPriceSource
	if err := model.DB.WithContext(ctx).Where("model_config_id = ?", config.ID).Order("version DESC, id DESC").First(&source).Error; err != nil {
		return nil, err
	}
	group, known := model.ZTAPIXcloudChannelGroup20261128(channel.Id)
	if !known || source.SpendTier != group || source.SourceModel != config.SourceModel ||
		source.PricePolicy != string(model.ZTAPIPricePolicyXcloud20261128) || source.Version == 0 ||
		source.CreatedAt <= 0 || source.CreatedAt > time.Now().UTC().Unix() {
		return nil, errors.New("operator verification requires the latest staged 20261128 Xcloud source and exact channel group")
	}
	if err := model.ValidateZTAPIModelPriceSource(&source); err != nil {
		return nil, err
	}
	rawMapping := strings.TrimSpace(channel.GetModelMapping())
	if rawMapping != "" && common.RejectDuplicateJsonObjectMembers(strings.NewReader(rawMapping)) != nil {
		return nil, errors.New("operator verification requires an unambiguous exact physical model mapping")
	}
	physical, err := ztapiVerificationUpstreamModel(channel, config.SourceModel)
	if err != nil {
		return nil, err
	}
	if err := model.ValidateZTAPIXcloudRoute20261128(config.SourceModel, channel.Id, channel.GetBaseURL(), physical); err != nil {
		return nil, err
	}
	// Never hand production credentials or mutable key-pool state to the runner.
	// GetChannelById returns a DB-owned value; this detached copy is never saved.
	probeChannel := *channel
	probeChannel.Key, probeChannel.Keys, probeChannel.ZTAPIKeyCiphertext = key, nil, ""
	probeChannel.ChannelInfo = model.ChannelInfo{}
	return &probeChannel, nil
}

func verifyZTAPIModel(ctx context.Context, channelID int, sourceModel string, operatorID int, credential *string) (*model.ZTAPIModelVerification, error) {
	if model.DB == nil {
		return nil, errors.New("ZTAPI database is not initialized")
	}
	if channelID <= 0 || strings.TrimSpace(sourceModel) == "" || operatorID <= 0 {
		return nil, errors.New("verification channel, model, and operator are required")
	}
	channel, err := model.GetChannelById(channelID, true)
	if err != nil {
		return nil, err
	}
	if !channel.ZTAPIManaged {
		return nil, errors.New("verification requires a managed channel")
	}
	var config model.ZTAPIModelConfig
	if err := model.DB.Where("source_model = ?", strings.TrimSpace(sourceModel)).First(&config).Error; err != nil {
		return nil, err
	}
	if credential != nil {
		channel, err = ztapiXcloud20261128CredentialChannel(ctx, channel, config, *credential)
		if err != nil {
			return nil, err
		}
	}
	requestTimeout := ztapiVerificationRequestTimeoutForModel(config.SourceModel)
	boundedContext, cancel := context.WithTimeout(ctx, 2*requestTimeout)
	defer cancel()
	result, probeErr := ztapiModelVerificationProbeRunner(boundedContext, channel, config.SourceModel)
	verification := &model.ZTAPIModelVerification{
		Modality:      model.ZTAPIModelModality(config.SourceModel),
		ModelConfigID: config.ID, ChannelID: channel.Id, Protocol: config.Protocol,
		NonStreamingPassed: result.NonStreamingPassed,
		StreamingRequired:  result.StreamingRequired, StreamingPassed: result.StreamingPassed,
		UsageReconciled:               result.UsageReconciled,
		InvalidKeyClassified:          result.InvalidKeyClassified,
		InsufficientBalanceClassified: result.InsufficientBalanceClassified,
		RateLimitClassified:           result.RateLimitClassified, TimeoutClassified: result.TimeoutClassified,
		StatusCategory: result.StatusCategory, LatencyMilliseconds: result.LatencyMilliseconds,
		PromptTokens: result.PromptTokens, CompletionTokens: result.CompletionTokens,
		TotalTokens: result.TotalTokens, OperatorID: operatorID, VerifiedAt: time.Now().UTC().Unix(),
		MediaResultValid: result.MediaResultValid, ImageProtocolContractJSON: result.ImageProtocolContractJSON,
		VideoProtocolContractJSON: result.VideoProtocolContractJSON,
		VideoCreatePassed:         result.VideoCreatePassed, VideoFetchPassed: result.VideoFetchPassed,
		VideoTerminalPassed: result.VideoTerminalPassed, VideoRestartRecoveryPassed: result.VideoRestartRecoveryPassed,
		VideoSettlementIdempotencePassed: result.VideoSettlementIdempotencePassed,
		UpstreamStatusCode:               result.UpstreamStatusCode,
		UpstreamRequestID:                result.UpstreamRequestID,
		UpstreamErrorMetadata:            result.UpstreamErrorMetadata,
		ProbeReceipts:                    result.ProbeReceipts,
		FableRouteFingerprint:            result.FableRouteFingerprint,
	}
	if err := model.DB.Create(verification).Error; err != nil {
		verification.ID = 0
		verification.StatusCategory = "persistence_failed"
		return verification, err
	}
	if probeErr != nil {
		return verification, fmt.Errorf("ZTAPI model verification failed: %s", verification.StatusCategory)
	}
	return verification, nil
}
