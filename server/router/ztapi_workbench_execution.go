package router

import (
	"crypto/subtle"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/gin-gonic/gin"
)

const (
	workbenchResponsesProtocol = "responses"
	workbenchMessagesProtocol  = "messages"
)

func validJointWorkbenchPin(pin WorkbenchAcceptanceModel) bool {
	e := pin.Execution
	if e == nil || e.Role != "project" ||
		e.PriceSourceID < 1 || e.PriceSourceVersion < 1 || !validWorkbenchDigest(e.ReceiptSHA256) ||
		!workbenchAcceptanceModelName.MatchString(e.SourceModel) || !workbenchAcceptanceModelName.MatchString(e.UpstreamModel) ||
		!validWorkbenchDispatchBinding(pin) || !validWorkbenchDigest(pin.CredentialSHA256) {
		return false
	}
	if e.ImageInputs != "" || e.MaxInputTokensPerImage != 0 || e.ImageReceiptSHA256 != "" || e.ImageProbeBodySHA256 != "" {
		// A text or general supplier receipt cannot authorize image metering.
		if !e.UsesInlineImages() || (e.ImageProbeBodySHA256 == "" && (!validWorkbenchDigest(e.ImageReceiptSHA256) || e.ImageReceiptSHA256 == e.ReceiptSHA256)) ||
			e.ImageProbeBodySHA256 != "" && (!validWorkbenchDigest(e.ImageProbeBodySHA256) || e.ImageReceiptSHA256 != "") {
			return false
		}
	}
	origin, _ := url.Parse(pin.UpstreamOrigin)
	if origin.RawPath != "" || (origin.Path != "" && origin.Path != "/hub") {
		return false
	}
	if pin.Model == model.ZTAPIWorkbenchKimiResponsesModel || e.SourceModel == model.ZTAPIWorkbenchKimiResponsesSource ||
		e.UpstreamModel == model.ZTAPIWorkbenchKimiResponsesSource {
		return pin.Model == model.ZTAPIWorkbenchKimiResponsesModel && pin.ChannelID == model.ZTAPIWorkbenchKimiResponsesChannel &&
			pin.UpstreamOrigin == model.ZTAPIWorkbenchKimiResponsesOrigin && e.ClientProtocol == workbenchResponsesProtocol &&
			e.UpstreamProtocol == "chat-completions" && e.SourceModel == model.ZTAPIWorkbenchKimiResponsesSource &&
			e.UpstreamModel == model.ZTAPIWorkbenchKimiResponsesSource
	}
	switch e.ClientProtocol {
	case workbenchMessagesProtocol:
		if e.UsesNativeSonnetMessages() {
			return pin.Model == model.ZTAPIWorkbenchNativeSonnetModel &&
				pin.ChannelID == model.ZTAPIWorkbenchNativeSonnetChannel && origin.Path == ""
		}
		return e.UpstreamProtocol == "chat-completions" &&
			pin.Model == model.ZTAPIWorkbenchOpusBetaModel && pin.ChannelID == model.ZTAPIWorkbenchOpusBetaChannel &&
			pin.UpstreamOrigin == model.ZTAPIWorkbenchOpusBetaOrigin &&
			e.SourceModel == model.ZTAPIWorkbenchOpusBetaSource && e.UpstreamModel == model.ZTAPIWorkbenchOpusBetaMapping
	case workbenchResponsesProtocol:
		return e.UpstreamProtocol == workbenchResponsesProtocol &&
			!openaicompat.ShouldResponsesUseChatCompletions(e.UpstreamModel)
	default:
		return false
	}
}

func validJointPlatformModels(models []WorkbenchAcceptanceModel) bool {
	if len(models) != 3 {
		return false
	}
	seen := make(map[string]bool, len(models))
	for _, pin := range models {
		if seen[pin.Model] || !validJointWorkbenchPin(pin) || pin.Execution.ImageProbeBodySHA256 != "" {
			return false
		}
		seen[pin.Model] = true
		switch pin.Model {
		case model.ZTAPIWorkbenchOpusBetaModel:
			if pin.Execution.UpstreamProtocol != "chat-completions" || pin.Execution.UsesInlineImages() {
				return false
			}
		case model.ZTAPIWorkbenchDeepSeekModel:
			if !workbenchDeepSeekReleasePin(pin) {
				return false
			}
		case "zt-gpt-6.1-sol":
			if pin.ChannelID != 2 || pin.UpstreamOrigin != model.ZTAPIWorkbenchOpusBetaOrigin || !pin.Execution.UsesInlineImages() ||
				pin.Execution.SourceModel != "gpt-6.1-sol" || pin.Execution.UpstreamModel != "gpt-6.1-sol-hc" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func workbenchDeepSeekReleasePin(pin WorkbenchAcceptanceModel) bool {
	e := pin.Execution
	return pin.Model == model.ZTAPIWorkbenchDeepSeekModel && pin.ChannelID == 2 &&
		pin.UpstreamOrigin == model.ZTAPIWorkbenchOpusBetaOrigin && e != nil &&
		e.SourceModel == model.ZTAPIWorkbenchDeepSeekSource && e.UpstreamModel == model.ZTAPIWorkbenchDeepSeekSource &&
		e.ClientProtocol == workbenchResponsesProtocol && e.UpstreamProtocol == workbenchResponsesProtocol &&
		e.ImageInputs == "" && e.MaxInputTokensPerImage == 0 && e.ImageReceiptSHA256 == "" && e.ImageProbeBodySHA256 == ""
}

func jointWorkbenchProvider(pin WorkbenchAcceptanceModel, cap model.ZTAPIWorkbenchPilotPolicy, now time.Time) string {
	e := pin.Execution
	if e.ClientProtocol == workbenchMessagesProtocol {
		return model.ZTAPIProviderAnthropic
	}
	family, source := "", ""
	switch pin.Model {
	case model.ZTAPIWorkbenchKimiResponsesModel:
		family, source = model.ZTAPIProviderMoonshot, model.ZTAPIWorkbenchKimiResponsesSource
	case "zt-gemini-3.5-flash":
		family, source = model.ZTAPIProviderGoogle, "gemini-3.5-flash"
	case model.ZTAPIWorkbenchDeepSeekModel:
		if workbenchDeepSeekReleasePin(pin) && (cap.BatchID == "" ||
			!cap.MeteringSample && cap.ValidAt(now) && cap.PublicModel == pin.Model &&
				cap.ChannelID == pin.ChannelID && cap.UpstreamModel == e.UpstreamModel) {
			return model.ZTAPIProviderDeepSeek
		}
		family, source = model.ZTAPIProviderDeepSeek, model.ZTAPIWorkbenchDeepSeekSource
	case "zt-glm-5.3":
		family, source = model.ZTAPIProviderGLM, "glm-5.3"
	default:
		return model.ZTAPIProviderOpenAI
	}
	if e.SourceModel != source || !cap.MeteringSample || !cap.ValidAt(now) || cap.PublicModel != pin.Model ||
		cap.ChannelID != pin.ChannelID || cap.UpstreamModel != e.UpstreamModel {
		return ""
	}
	return family
}

func (p workbenchAcceptancePolicy) jointDirectRoute(c *gin.Context, pin WorkbenchAcceptanceModel, group string) bool {
	e := pin.Execution
	if !validJointWorkbenchPin(pin) {
		return false
	}
	pub, err := model.GetZTAPIRuntimePublication(pin.Model)
	if err != nil || pub.PublicName != pin.Model || pub.Version != pin.Version || pub.SnapshotID != pin.SnapshotID ||
		pub.Modality != model.ZTAPIModalityText || pub.Protocol != model.ZTAPIProtocolOpenAICompatible ||
		pub.SourceModel != e.SourceModel || pub.PriceSourceID != e.PriceSourceID || pub.PriceSourceVersion != e.PriceSourceVersion {
		return false
	}
	family := jointWorkbenchProvider(pin, p.jointCaps[pin.Model], time.Now())
	if family == "" || pub.ProviderFamily != family {
		return false
	}
	channel, err := model.ZTAPIWorkbenchCurrentDirectChannel(c.Request.Context(), pub, group, pin.ChannelID)
	if err != nil || channel.Type != constant.ChannelTypeOpenAI || channel.ChannelInfo.IsMultiKey ||
		channel.BaseURL == nil || strings.TrimSuffix(*channel.BaseURL, "/") != pin.UpstreamOrigin ||
		!workbenchCredentialMatches(channel.Key, pin.CredentialSHA256) ||
		model.ZTAPIWorkbenchMappedModel(channel.GetModelMapping(), e.SourceModel) != e.UpstreamModel ||
		!emptyWorkbenchChannelOverride(channel.ParamOverride) || !emptyWorkbenchChannelOverride(channel.HeaderOverride) ||
		channel.OpenAIOrganization != nil && *channel.OpenAIOrganization != "" {
		return false
	}
	var setting dto.ChannelSettings
	if channel.Setting != nil && *channel.Setting != "" &&
		!decodeWorkbenchChannelSetting(*channel.Setting, &setting) {
		return false
	}
	var other dto.ChannelOtherSettings
	if channel.OtherSettings != "" && !decodeWorkbenchChannelSetting(channel.OtherSettings, &other) {
		return false
	}
	return !setting.PassThroughBodyEnabled && setting.Proxy == "" && setting.SystemPrompt == "" &&
		!setting.SystemPromptOverride && !setting.ForceFormat && !setting.ThinkingToContent &&
		len(setting.ZTAPIHealthCredentialHeaders) == 0 && !other.AllowSpeed && !other.AllowInferenceGeo && !other.AllowServiceTier
}

func decodeWorkbenchChannelSetting(raw string, dst any) bool {
	return common.RejectDuplicateJsonObjectMembers(strings.NewReader(raw)) == nil &&
		common.DecodeJsonStrict(strings.NewReader(raw), dst) == nil
}

func emptyWorkbenchChannelOverride(raw *string) bool {
	return raw == nil || strings.TrimSpace(*raw) == "" || strings.TrimSpace(*raw) == "{}"
}

func workbenchCredentialMatches(key, digest string) bool {
	return strings.TrimSpace(key) != "" && !strings.ContainsAny(key, "\r\n") &&
		subtle.ConstantTimeCompare([]byte(common.HashZTAPIKey(key)), []byte(digest)) == 1
}

func (p workbenchAcceptancePolicy) modelProtocol(id string) string {
	if p.jointExecution {
		if e := p.models[id].Execution; e != nil {
			return e.ClientProtocol
		}
		return ""
	}
	if p.messagesChannelType != 0 {
		return workbenchMessagesProtocol
	}
	return workbenchResponsesProtocol
}

func workbenchRouteProtocol(path string) string {
	switch path {
	case "/__workbench_budget/reserve", "/__workbench_budget/responses":
		return workbenchResponsesProtocol
	case "/__workbench_budget/messages/reserve", "/__workbench_budget/messages":
		return workbenchMessagesProtocol
	default:
		return ""
	}
}

func jointSelectedChannelMatches(c *gin.Context, pin WorkbenchAcceptanceModel) bool {
	return common.GetContextKeyInt(c, constant.ContextKeyChannelType) == constant.ChannelTypeOpenAI &&
		model.ZTAPIWorkbenchMappedModel(common.GetContextKeyString(c, constant.ContextKeyChannelModelMapping), pin.Model) == pin.Execution.UpstreamModel &&
		len(common.GetContextKeyStringMap(c, constant.ContextKeyChannelParamOverride)) == 0 &&
		len(common.GetContextKeyStringMap(c, constant.ContextKeyChannelHeaderOverride)) == 0 &&
		common.GetContextKeyString(c, constant.ContextKeyChannelOrganization) == ""
}
