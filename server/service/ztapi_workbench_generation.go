package service

import (
	"encoding/json"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

type workbenchGenerationControl struct {
	effort string
	budget int
}

// A nil policy admits only legacy requests with no top-level control.
type workbenchGenerationWire struct {
	efforts []string
	control workbenchGenerationControl
}

func (w *workbenchGenerationWire) reasoning(raw json.RawMessage) bool {
	if raw == nil {
		return true
	}
	obj := workbenchImageObject(raw, "effort")
	return obj != nil && w.setEffort(obj["effort"])
}

func (w *workbenchGenerationWire) setEffort(raw json.RawMessage) bool {
	effort := workbenchImageString(raw)
	if w == nil || effort == "" || !slices.Contains(w.efforts, effort) {
		return false
	}
	w.control.effort = effort
	return true
}

func (w *workbenchGenerationWire) thinking(raw json.RawMessage, maxTokens int) bool {
	if raw == nil {
		return true
	}
	obj := workbenchImageObject(raw, "type", "budget_tokens")
	var budget int
	if w == nil || obj == nil || workbenchImageString(obj["type"]) != "enabled" ||
		common.Unmarshal(obj["budget_tokens"], &budget) != nil || budget >= maxTokens {
		return false
	}
	if !w.allowsBudget(budget) {
		return false
	}
	w.control.budget = budget
	return true
}

func (w *workbenchGenerationWire) allowsBudget(budget int) bool {
	effort := workbenchThinkingBudgetEffort(budget)
	return effort != "" && slices.Contains(w.efforts, effort)
}

func workbenchThinkingBudgetEffort(budget int) string {
	switch budget {
	case 1024:
		return "low"
	case 2048:
		return "medium"
	case 4096:
		return "high"
	default:
		return ""
	}
}

func (control workbenchGenerationControl) outboundWire() workbenchGenerationWire {
	effort := control.effort
	if control.budget != 0 {
		effort = workbenchThinkingBudgetEffort(control.budget)
	}
	if effort == "" {
		return workbenchGenerationWire{}
	}
	return workbenchGenerationWire{efforts: []string{effort}}
}

func workbenchGenerationEfforts(snapshot *relaycommon.ZTAPIPublicationSnapshot, e model.ZTAPIWorkbenchExecution, protocol types.RelayFormat) []string {
	if !workbenchExecutionMatchesSnapshot(e, snapshot) || e.PinnedChannelID <= 0 ||
		snapshot.PriceSourceID <= 0 || snapshot.PriceSourceVersion == 0 ||
		e.IsRC39VisionMetering() || e.ImageProbeBodySHA256 != "" {
		return nil
	}
	switch protocol {
	case types.RelayFormatClaude:
		if e.ClientProtocol != "messages" || e.UpstreamProtocol != "messages" {
			return nil
		}
	case types.RelayFormatOpenAIResponses:
		if e.ClientProtocol != "responses" || (e.UpstreamProtocol != "responses" && e.UpstreamProtocol != "chat-completions") {
			return nil
		}
	default:
		return nil
	}
	return model.ZTAPIWorkbenchGenerationEfforts(snapshot.PublicName, e)
}

func workbenchGenerationForContext(c *gin.Context, snapshot *relaycommon.ZTAPIPublicationSnapshot, protocol types.RelayFormat) workbenchGenerationWire {
	if c == nil || c.Request == nil || IsZTAPIWorkbenchOpusBeta(c) {
		return workbenchGenerationWire{}
	}
	e, _ := model.ZTAPIWorkbenchExecutionFromContext(c.Request.Context())
	return workbenchGenerationWire{efforts: workbenchGenerationEfforts(snapshot, e, protocol)}
}
