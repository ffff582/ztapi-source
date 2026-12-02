package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const workbenchRelayHoldKey = "ztapi_workbench_native_hold"
const workbenchPilotPolicyKey = "ztapi_workbench_native_pilot_policy"
const workbenchOpusBetaKey = "ztapi_workbench_native_opus_beta"
const workbenchImagePreflightKey = "ztapi_workbench_image_preflight"

func BindZTAPIWorkbenchOpusBeta(c *gin.Context) {
	c.Set(workbenchOpusBetaKey, true)
}

func IsZTAPIWorkbenchOpusBeta(c *gin.Context) bool {
	return c.GetBool(workbenchOpusBetaKey)
}

func BindZTAPIWorkbenchPilotPolicy(c *gin.Context, policy model.ZTAPIWorkbenchPilotPolicy) {
	c.Set(workbenchPilotPolicyKey, policy)
}

func ZTAPIWorkbenchPilotPolicies(c *gin.Context) []model.ZTAPIWorkbenchPilotPolicy {
	if value, ok := c.Get(workbenchPilotPolicyKey); ok {
		if p, ok := value.(model.ZTAPIWorkbenchPilotPolicy); ok {
			return []model.ZTAPIWorkbenchPilotPolicy{p}
		}
	}
	return nil
}

var workbenchRelayUUID = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)

type workbenchRelayHold struct {
	task, hold string
	messages   bool
}

type workbenchImageDispatch struct {
	bound        workbenchRelayHold
	authorized   ZTAPIWorkbenchImageAuthorization
	parts        [ZTAPIWorkbenchMaxImageCount]workbenchImagePart
	upstream     string
	protocol     types.RelayFormat
	approvedPath string
}

// BindZTAPIWorkbenchRelayHold is an explicit opt-in by an authenticated route.
// Ordinary relay requests cannot opt in by supplying client headers alone.
func BindZTAPIWorkbenchRelayHold(c *gin.Context, task, hold string) {
	c.Set(workbenchRelayHoldKey, workbenchRelayHold{task: task, hold: hold})
}

func BindZTAPIWorkbenchMessagesHold(c *gin.Context, task, hold string) {
	c.Set(workbenchRelayHoldKey, workbenchRelayHold{task: task, hold: hold, messages: true})
}

func IsZTAPIWorkbenchRelay(c *gin.Context) bool {
	if c == nil {
		return false
	}
	_, ok := c.Get(workbenchRelayHoldKey)
	return ok
}

func IsZTAPIWorkbenchMessagesRelay(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, _ := c.Get(workbenchRelayHoldKey)
	hold, ok := v.(workbenchRelayHold)
	return ok && hold.messages
}

func workbenchRelayError(status int) *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("workbench reservation unavailable"), types.ErrorCodeInvalidRequest, status, types.ErrOptionWithSkipRetry())
}

// PreflightZTAPIWorkbenchRelay runs after the hold is bound but before Relay
// parses token/media metadata. It does not claim or debit a hold.
func PreflightZTAPIWorkbenchRelay(c *gin.Context, format types.RelayFormat) *types.NewAPIError {
	if c == nil || c.Request == nil {
		return workbenchRelayError(http.StatusBadRequest)
	}
	c.Set(workbenchImagePreflightKey, nil)
	value, _ := c.Get(workbenchRelayHoldKey)
	bound, ok := value.(workbenchRelayHold)
	if !ok || !workbenchRelayUUID.MatchString(bound.task) || !workbenchRelayUUID.MatchString(bound.hold) ||
		(bound.messages && format != types.RelayFormatClaude) || (!bound.messages && format != types.RelayFormatOpenAIResponses) {
		return workbenchRelayError(http.StatusBadRequest)
	}
	price := relaycommon.GetZTAPIPublicationSnapshot(c)
	if price == nil || price.PublicName == "" {
		return workbenchRelayError(http.StatusConflict)
	}
	capability, imageEnabled := ZTAPIWorkbenchImageCapabilityForContext(c.Request.Context(), price, format)
	limit := int64(ZTAPIWorkbenchMaxWire)
	if imageEnabled {
		limit = ZTAPIWorkbenchMaxImageWire
	}
	if c.Request.ContentLength > limit {
		return workbenchRelayError(http.StatusRequestEntityTooLarge)
	}
	if c.Request.Body == nil {
		return workbenchRelayError(http.StatusBadRequest)
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		if common.IsRequestBodyTooLargeError(err) {
			return workbenchRelayError(http.StatusRequestEntityTooLarge)
		}
		return workbenchRelayError(http.StatusBadRequest)
	}
	if storage.Size() > limit {
		return workbenchRelayError(http.StatusRequestEntityTooLarge)
	}
	body, err := storage.Bytes()
	if err != nil {
		return workbenchRelayError(http.StatusBadRequest)
	}
	validateText := ZTAPIWorkbenchWireOutput
	if bound.messages {
		validateText = ZTAPIWorkbenchMessagesOutput
	}
	if _, err := validateText(body, price.PublicName); err == nil {
		return nil
	}
	if !json.Valid(body) {
		return workbenchRelayError(http.StatusBadRequest)
	}
	policies := ZTAPIWorkbenchPilotPolicies(c)
	execution, _ := model.ZTAPIWorkbenchExecutionFromContext(c.Request.Context())
	if !imageEnabled || IsZTAPIWorkbenchOpusBeta(c) || len(policies) != 0 && !policies[0].Native ||
		execution.ImageProbeBodySHA256 != "" && (len(policies) != 1 || policies[0].ProbeBodySHA256 != execution.ImageProbeBodySHA256 ||
			common.HashZTAPIKey(string(body)) != execution.ImageProbeBodySHA256) ||
		c.GetInt("id") < 1 || c.GetInt("token_id") < 1 {
		return workbenchRelayError(http.StatusConflict)
	}
	if model.DB == nil {
		return workbenchRelayError(http.StatusServiceUnavailable)
	}
	var row model.ZTAPIRequestSettlement
	err = model.DB.Where("operation_id = ? AND workbench_task_id = ? AND user_id = ? AND token_id = ? AND public_model = ?",
		bound.hold, bound.task, c.GetInt("id"), c.GetInt("token_id"), price.PublicName).Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return workbenchRelayError(http.StatusConflict)
		}
		return workbenchRelayError(http.StatusServiceUnavailable)
	}
	frozen, err := common.Marshal(price)
	if err != nil || string(frozen) != row.PriceSnapshotJSON || row.Status != model.ZTAPISettlementReserved || row.Dispatched ||
		row.TokenUnlimited || row.TokenReservedQuota != row.ReservedQuota || (row.WorkbenchStage != "main" && row.WorkbenchStage != "child") ||
		row.WorkbenchOutboundMax != len(body) || row.WorkbenchBodySHA256 != common.HashZTAPIKey(string(body)) {
		return workbenchRelayError(http.StatusConflict)
	}
	auth, images, err := authorizeWorkbenchImageWire(body, price, format, capability)
	if err != nil || auth.MaxOutput != row.WorkbenchOutputMax {
		return workbenchRelayError(http.StatusBadRequest)
	}
	if auth.ReservedQuota > row.ReservedQuota {
		return workbenchRelayError(http.StatusPaymentRequired)
	}
	if execution.ImageProbeBodySHA256 != "" && (auth.ImageCount != 1 || auth.ImageDecodedBytes > 4096) {
		return workbenchRelayError(http.StatusBadRequest)
	}
	c.Set(workbenchImagePreflightKey, &workbenchImageDispatch{bound: bound, authorized: auth, parts: images.parts,
		upstream: execution.UpstreamModel, protocol: format})
	return nil
}

func adoptZTAPIWorkbenchHold(c *gin.Context, amount int, info *relaycommon.RelayInfo) *types.NewAPIError {
	value, _ := c.Get(workbenchRelayHoldKey)
	bound, ok := value.(workbenchRelayHold)
	if !ok || !workbenchRelayUUID.MatchString(bound.task) || !workbenchRelayUUID.MatchString(bound.hold) || info == nil ||
		info.UserId < 1 || info.TokenId < 1 || info.TokenUnlimited || info.Billing != nil || amount < 0 || info.IsChannelTest ||
		info.UserSetting.BillingPreference == "subscription_only" {
		return workbenchRelayError(http.StatusBadRequest)
	}
	policy, _ := c.Get(workbenchPilotPolicyKey)
	pilot, _ := policy.(model.ZTAPIWorkbenchPilotPolicy)
	opusBeta := IsZTAPIWorkbenchOpusBeta(c)
	nativeSonnet := bound.messages && !opusBeta && (pilot.BatchID == "" || pilot.Native) &&
		ZTAPIWorkbenchNativeSonnetMessages(c.Request.Context(), info.ZTAPIPublicationSnapshot)
	if bound.messages {
		valid := nativeSonnet || pilot.BatchID != "" && pilot.UserID == info.UserId && pilot.PublicModel != "" && pilot.PublicModel == info.OriginModelName
		if opusBeta {
			valid = pilot.BatchID == "" && info.OriginModelName == model.ZTAPIWorkbenchOpusBetaModel
		}
		if info.RelayFormat != types.RelayFormatClaude || info.RequestURLPath != "/v1/messages" ||
			!valid {
			return workbenchRelayError(http.StatusBadRequest)
		}
	} else if info.RelayMode != relayconstant.RelayModeResponses || pilot.PublicModel != "" && !pilot.Native || opusBeta {
		return workbenchRelayError(http.StatusBadRequest)
	}
	price := info.ZTAPIPublicationSnapshot
	if price == nil || price.Modality != model.ZTAPIModalityText || price.PublicationID <= 0 || price.Version == 0 ||
		price.PublicName != info.OriginModelName || price.SourceModel == "" || len(price.AllowedChannelIDs) == 0 {
		return workbenchRelayError(http.StatusConflict)
	}
	var row model.ZTAPIRequestSettlement
	if model.DB == nil {
		return workbenchRelayError(http.StatusServiceUnavailable)
	}
	err := model.DB.Where("operation_id = ? AND workbench_task_id = ? AND user_id = ? AND token_id = ? AND public_model = ?", bound.hold, bound.task, info.UserId, info.TokenId, price.PublicName).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return workbenchRelayError(http.StatusConflict)
	}
	if err != nil {
		return workbenchRelayError(http.StatusServiceUnavailable)
	}
	preflight, _ := c.Get(workbenchImagePreflightKey)
	image, _ := preflight.(*workbenchImageDispatch)
	limit := ZTAPIWorkbenchMaxWire
	if image != nil {
		if bound.messages && !nativeSonnet || image.bound != bound || opusBeta || pilot.BatchID != "" && !pilot.Native || info.RelayFormat != image.protocol ||
			(row.WorkbenchStage != "main" && row.WorkbenchStage != "child") || image.authorized.BodySHA256 != row.WorkbenchBodySHA256 ||
			image.authorized.OutboundBytes != row.WorkbenchOutboundMax || image.authorized.MaxOutput != row.WorkbenchOutputMax ||
			image.authorized.ReservedQuota > row.ReservedQuota {
			return workbenchRelayError(http.StatusConflict)
		}
		limit = ZTAPIWorkbenchMaxImageWire
	}
	if row.OperationID != bound.hold || row.WorkbenchTaskID != bound.task || row.Status != model.ZTAPISettlementReserved || row.Dispatched || row.TokenUnlimited ||
		row.TokenReservedQuota != row.ReservedQuota || row.WorkbenchOutboundMax < 1 || row.WorkbenchOutboundMax > limit ||
		row.WorkbenchOutputMax < 1 || row.WorkbenchOutputMax > 4096 {
		return workbenchRelayError(http.StatusConflict)
	}
	if int64(amount) > row.ReservedQuota {
		return workbenchRelayError(http.StatusPaymentRequired)
	}
	frozen, err := common.Marshal(price)
	if err != nil || string(frozen) != row.PriceSnapshotJSON {
		return workbenchRelayError(http.StatusConflict)
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage.Size() > int64(limit) {
		return workbenchRelayError(http.StatusBadRequest)
	}
	body, err := storage.Bytes()
	if err != nil {
		return workbenchRelayError(http.StatusConflict)
	}
	digest := common.HashZTAPIKey(string(body))
	if bound.messages && image == nil {
		output, parseErr := ZTAPIWorkbenchMessagesOutput(body, price.PublicName)
		if parseErr != nil || output != row.WorkbenchOutputMax || row.WorkbenchBodySHA256 == "" ||
			(row.WorkbenchStage != "main" && row.WorkbenchStage != "child") {
			return workbenchRelayError(http.StatusConflict)
		}
	} else if image == nil {
		output, parseErr := ZTAPIWorkbenchWireOutput(body, price.PublicName)
		if parseErr != nil || output > row.WorkbenchOutputMax {
			return workbenchRelayError(http.StatusConflict)
		}
		if row.WorkbenchBodySHA256 == "" && row.WorkbenchStage == "continuation" {
			if err := model.BindZTAPIWorkbenchContinuation(bound.task, bound.hold, info.UserId, info.TokenId, digest, string(frozen), int64(len(body))); err != nil {
				return workbenchRelayError(http.StatusConflict)
			}
			row.WorkbenchBodySHA256 = digest
		}
	}
	if digest != row.WorkbenchBodySHA256 {
		return workbenchRelayError(http.StatusConflict)
	}
	execution, pinned := model.ZTAPIWorkbenchExecutionFromContext(c.Request.Context())
	nativeDeepSeek := pinned && !bound.messages && image == nil && !pilot.MeteringSample &&
		execution.UsesNativeDeepSeekResponses() && price.PublicName == model.ZTAPIWorkbenchDeepSeekModel &&
		price.SourceModel == execution.SourceModel && price.PriceSourceID == execution.PriceSourceID &&
		price.PriceSourceVersion == execution.PriceSourceVersion &&
		slices.Equal(price.AllowedChannelIDs, []int{model.ZTAPIWorkbenchDeepSeekChannel})
	info.RequestId = row.RequestID
	info.FinalPreConsumedQuota = int(row.ReservedQuota)
	info.BillingSource = BillingSourceWallet
	info.Billing = &ztapiDurableBilling{row: &row, info: info, pilot: pilot, opusBeta: opusBeta,
		workbenchNativeSonnet: nativeSonnet, workbenchNativeDeepSeek: nativeDeepSeek, workbenchImage: image}
	return nil
}

// CheckZTAPIWorkbenchOutbound runs against the final, rewritten HTTP request
// before an attempt is recorded. Image bodies are permitted only on preflighted
// native routes and must preserve the exact approved image parts.
func CheckZTAPIWorkbenchOutbound(info *relaycommon.RelayInfo, req *http.Request) error {
	if info == nil {
		return model.ErrZTAPISettlementInvalid
	}
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok || s.row.WorkbenchTaskID == "" {
		return model.ErrZTAPISettlementInvalid
	}
	image := s.workbenchImage
	if image != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		image.approvedPath = ""
	}
	if req == nil || req.URL == nil || info.ChannelMeta == nil || info.ZTAPIPublicationSnapshot == nil ||
		req.Method != http.MethodPost || req.URL.RawPath != "" || req.URL.RawQuery != "" || req.URL.ForceQuery || req.URL.Fragment != "" || req.Body == nil ||
		!strings.HasPrefix(req.Header.Get("Content-Type"), "application/json") {
		return fmt.Errorf("workbench outbound route or content type rejected: %w", model.ErrZTAPISettlementInvalid)
	}
	source := info.ZTAPIPublicationSnapshot.SourceModel
	upstream := info.UpstreamModelName
	if upstream == "" {
		return model.ErrZTAPISettlementInvalid
	}
	chatMode := openaicompat.ShouldResponsesUseChatCompletions(upstream)
	path := "/v1/responses"
	messages := s.pilot.PublicModel != "" && !s.pilot.Native || s.opusBeta || s.workbenchNativeSonnet
	if messages {
		publicModel, expectedModel, wirePath := s.pilot.PublicModel, s.pilot.UpstreamModel, s.pilot.ExpectedWirePath()
		path = s.pilot.ExpectedUpstreamPath()
		if s.opusBeta {
			publicModel, expectedModel = model.ZTAPIWorkbenchOpusBetaModel, model.ZTAPIWorkbenchOpusBetaMapping
			path, wirePath = model.ZTAPIWorkbenchChatPath, model.ZTAPIWorkbenchHubChatPath
			if source != model.ZTAPIWorkbenchOpusBetaSource || info.ChannelId != model.ZTAPIWorkbenchOpusBetaChannel ||
				strings.TrimSuffix(info.ChannelBaseUrl, "/") != model.ZTAPIWorkbenchOpusBetaOrigin || s.pilot.BatchID != "" {
				return model.ErrZTAPISettlementConflict
			}
		}
		if s.workbenchNativeSonnet {
			publicModel, expectedModel = model.ZTAPIWorkbenchNativeSonnetModel, model.ZTAPIWorkbenchNativeSonnetSource
			path, wirePath = model.ZTAPIWorkbenchMessagesPath, model.ZTAPIWorkbenchMessagesPath
			if source != model.ZTAPIWorkbenchNativeSonnetSource || info.ChannelId != model.ZTAPIWorkbenchNativeSonnetChannel || s.pilot.BatchID != "" && !s.pilot.Native {
				return model.ErrZTAPISettlementConflict
			}
		}
		chatMode = path == model.ZTAPIWorkbenchChatPath
		channel := constant.ChannelTypeAnthropic
		if chatMode || s.workbenchNativeSonnet {
			channel = constant.ChannelTypeOpenAI
		}
		if expectedModel == "" {
			expectedModel = source
		}
		if info.RelayFormat != types.RelayFormatClaude || info.ChannelType != channel ||
			req.URL.Path != wirePath || req.Header.Get("anthropic-beta") != "" ||
			!strings.HasPrefix(source, "claude-") || upstream != expectedModel || publicModel != s.row.PublicModel {
			return model.ErrZTAPISettlementConflict
		}
	} else if chatMode {
		path = "/v1/chat/completions"
	}
	if req.URL.String() != relaycommon.GetFullRequestURL(info.ChannelBaseUrl, path, info.ChannelType) {
		return fmt.Errorf("workbench outbound route differs from selected channel: %w", model.ErrZTAPISettlementInvalid)
	}
	limit := int64(s.row.WorkbenchOutboundMax)
	if req.ContentLength > limit {
		return model.ErrZTAPIWorkbenchBudget
	}
	data, err := io.ReadAll(io.LimitReader(req.Body, limit+1))
	closeErr := req.Body.Close()
	if err != nil || closeErr != nil || len(data) == 0 || int64(len(data)) > limit {
		return model.ErrZTAPIWorkbenchBudget
	}
	var output int
	if image != nil {
		if chatMode || info.RelayFormat != image.protocol || info.ChannelType != constant.ChannelTypeOpenAI ||
			upstream != image.upstream || messages != s.workbenchNativeSonnet ||
			!messages && openaicompat.ShouldResponsesUseChatCompletions(source) {
			return model.ErrZTAPISettlementConflict
		}
		images, maxOutput, parseErr := inspectWorkbenchImageWire(data, upstream, image.protocol)
		if parseErr != nil {
			return parseErr
		}
		if images.parts != image.parts || images.count != image.authorized.ImageCount ||
			images.decodedBytes != image.authorized.ImageDecodedBytes {
			return model.ErrZTAPISettlementConflict
		}
		quota, quoteErr := workbenchQuote(info.ZTAPIPublicationSnapshot, len(data)-images.encodedBytes, maxOutput, image.authorized.ImageInputTokens)
		if quoteErr != nil {
			return quoteErr
		}
		if quota > s.row.ReservedQuota {
			return model.ErrZTAPIWorkbenchBudget
		}
		output = maxOutput
	} else if messages && !chatMode {
		output, err = ZTAPIWorkbenchMessagesOutput(data, upstream)
		if err != nil {
			return err
		}
	} else if chatMode {
		var chat struct {
			Model       string          `json:"model"`
			Messages    json.RawMessage `json:"messages"`
			Stream      bool            `json:"stream"`
			MaxTokens   int             `json:"max_tokens"`
			MaxComplete int             `json:"max_completion_tokens"`
			Tools       json.RawMessage `json:"tools"`
			ToolChoice  string          `json:"tool_choice"`
			Parallel    *bool           `json:"parallel_tool_calls"`
			Options     struct {
				IncludeUsage bool `json:"include_usage"`
			} `json:"stream_options"`
		}
		kimi := source == model.ZTAPIWorkbenchKimiResponsesSource && upstream == source && !messages &&
			info.RelayFormat == types.RelayFormatOpenAIResponses && info.ChannelType == constant.ChannelTypeOpenAI &&
			info.ChannelId == model.ZTAPIWorkbenchKimiResponsesChannel && slices.Equal(info.ZTAPIPublicationSnapshot.AllowedChannelIDs, []int{info.ChannelId}) &&
			info.ChannelBaseUrl == model.ZTAPIWorkbenchKimiResponsesOrigin && req.URL.Path == model.ZTAPIWorkbenchHubChatPath &&
			s.row.PublicModel == model.ZTAPIWorkbenchKimiResponsesModel && info.ZTAPIPublicationSnapshot.PublicName == s.row.PublicModel &&
			s.pilot.Native && s.pilot.MeteringSample && !s.pilot.MeteringImage && s.pilot.BatchID != ""
		if (!strings.HasPrefix(source, "claude-") && !kimi) || !openaicompat.ShouldResponsesUseChatCompletions(source) ||
			!decodeWorkbenchWire(data, &chat) || chat.Model != upstream || !chat.Stream || !chat.Options.IncludeUsage ||
			(chat.MaxTokens != 0 && chat.MaxComplete != 0) || !workbenchToolChoice(chat.ToolChoice) ||
			!workbenchToolDeclarations(chat.Tools, false) || !workbenchTextInputForBridge(chat.Messages, false, messages) {
			return fmt.Errorf("workbench converted chat shape rejected: %w", model.ErrZTAPISettlementInvalid)
		}
		output = max(chat.MaxTokens, chat.MaxComplete)
	} else {
		if openaicompat.ShouldResponsesUseChatCompletions(source) {
			return model.ErrZTAPISettlementInvalid
		}
		output, err = ZTAPIWorkbenchWireOutput(data, upstream)
		if err != nil {
			return err
		}
	}
	if output > s.row.WorkbenchOutputMax {
		return fmt.Errorf("workbench outbound output limit exceeds hold: %w", model.ErrZTAPIWorkbenchBudget)
	}
	if output < 1 {
		return fmt.Errorf("workbench outbound controls rejected: %w", model.ErrZTAPISettlementInvalid)
	}
	if s.pilot.BatchID != "" {
		if s.pilot.UserID != s.row.UserID || s.pilot.ChannelID != info.ChannelId || s.pilot.Native &&
			(req.URL.Path != s.pilot.ExpectedWirePath() || s.row.PublicModel != s.pilot.PublicModel || upstream != s.pilot.UpstreamModel) ||
			!s.pilot.Native && !messages && (source != "claude-fable-5" || upstream != source || !chatMode || req.URL.Path != "/v1/chat/completions") {
			return model.ErrZTAPISettlementConflict
		}
	}
	if (s.pilot.BatchID != "" && !s.pilot.Native || s.opusBeta) && (len(data) > 131072 || output > 2048) {
		return model.ErrZTAPIWorkbenchPilotLimit
	}
	req.Body = io.NopCloser(bytes.NewReader(data))
	req.ContentLength = int64(len(data))
	req.GetBody = nil
	req.Header.Del("Idempotency-Key")
	req.Header.Del("X-Idempotency-Key")
	req.Header.Del("X-ZTAPI-Task")
	req.Header.Del("X-ZTAPI-Hold")
	req.Header.Del("X-ZTAPI-Workbench-Key")
	if image != nil {
		image.approvedPath = req.URL.Path
	}
	return nil
}
