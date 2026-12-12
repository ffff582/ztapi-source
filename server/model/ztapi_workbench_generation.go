package model

type workbenchResponseEffortEvidence struct {
	source, physical, upstreamProtocol string
	extra                              []string
}

// 2026-12-12, channel 2, listed in low/medium/high order in the probe ledger:
// Luna 5.6: req_76a21225fdccd528, req_a566ea634b1160c8, req_6febe7a3eaa8caf0.
// Luna 6: req_d536a1348b0c99bf, req_e8b80ae9ee3ef35d, req_9a05c754661b8835.
// Terra 6.1: req_f609e04378e8ba26, req_43ea5f5eb7b63162, req_5b0e2b76ecb6962c.
// DeepSeek: req_5c87ef29c7a9f0ca, req_055eea0fb6a7ee4a, req_5101d905723511ee.
// Kimi: req_f47641709f79d650, req_27947f2aed635260, req_b446cf45cef8667e.
// Sol 6.2: req_08c60c326e106e2a, req_3249c993e91676be, req_620ce6d98dec9e80.
// Sol 6.2 xhigh/max: req_3a85728cd2755dec, req_9241e17e33ec38ae.
// Astra 6.2: req_44935568f9934161, req_f77cacb6e8ee5311, req_11d46f9081b1f86d.
// Astra 6.2 xhigh/max: req_2c7cdfc8b77595a8, req_f0a95f960e12ad22.
var workbenchResponseEfforts20261212 = map[string]workbenchResponseEffortEvidence{
	"zt-gpt-5.6-luna":            {"gpt-5.6-luna", "gpt-5.6-luna-hc", "responses", []string{"none", "xhigh", "max"}},
	"zt-gpt-6-luna":              {"gpt-6-luna", "gpt-6-luna-hc", "responses", []string{"xhigh"}},
	"zt-gpt-6.1-terra":           {"gpt-6.1-terra", "gpt-6.1-terra-hc", "responses", []string{"none", "xhigh", "max"}},
	"zt-gpt-6.2-sol":             {"gpt-6.2-sol", "gpt-6.2-sol-hc", "responses", []string{"xhigh", "max"}},
	"zt-gpt-6.2-astra":           {"gpt-6.2-astra", "gpt-6.2-astra-hc", "responses", []string{"xhigh", "max"}},
	"zt-deepseek-v4-pro":         {"deepseek-v4-pro", "deepseek-v4-pro-prime", "chat-completions", nil},
	"zt-kimi-k3.1-pro-highspeed": {"kimi-k3.1-pro-highspeed", "kimi-k3.1-pro-highspeed-prime", "chat-completions", nil},
}

func workbenchResponseEffortReceipt(publicModel string, e ZTAPIWorkbenchExecution) (workbenchResponseEffortEvidence, bool) {
	r, ok := workbenchResponseEfforts20261212[publicModel]
	return r, ok && r.source == e.SourceModel && r.physical == e.UpstreamModel && r.upstreamProtocol == e.UpstreamProtocol
}

// ZTAPIWorkbenchSupportsReasoning does not imply that the current supplier
// route accepts controls. Pending entries in the reasoning registry identify
// reasoning models without asserting a verified effort vocabulary.
func ZTAPIWorkbenchSupportsReasoning(source string) bool {
	c, ok := ZTAPIReasoningCapabilityFor(source)
	return ok && c.Modality == ZTAPIModalityText && (len(c.ReasoningEfforts) != 0 || c.LiveValidationRequired)
}

// ZTAPIWorkbenchGenerationEfforts is the wire-v1 policy for a trusted pinned
// execution. Do not use public aliases or provider family as route authority.
// RC53 negotiates the field, not individual levels, so all three RC53 values
// must be supported before publishing the field.
func ZTAPIWorkbenchGenerationEfforts(publicModel string, e ZTAPIWorkbenchExecution) []string {
	if e.PinnedChannelID != 2 || e.ClientProtocol != "responses" || e.ImageProbeBodySHA256 != "" {
		return nil
	}
	if _, ok := ApprovedJointPlatformExecutionPin(publicModel, e.PinnedChannelID, ZTAPIWorkbenchOpusBetaOrigin, e); !ok {
		return nil
	}
	if _, ok := workbenchResponseEffortReceipt(publicModel, e); ok {
		return []string{"low", "medium", "high"}
	}
	switch e.UpstreamProtocol {
	case "responses":
		// The exact Yunxin Responses model declared this set in its rejection
		// of none (req_cc0a838be40082b5); production high requests also settled.
		if e.SourceModel == "gpt-6.1-sol" {
			return []string{"low", "medium", "high"}
		}
	case "chat-completions":
		// The per-model 2026-11-05 supplier Chat receipts in the reasoning
		// registry accepted all three. Do not promote later or -prime SKUs.
		switch e.SourceModel {
		case "glm-5", "glm-5.1", "kimi-k2.5", "kimi-k2.6", "kimi-k2.7-code":
			return []string{"low", "medium", "high"}
		}
	}
	// Current native Claude pins use models incompatible with the RC53
	// manual budget wire. Chat-bridged Claude is not a substitute.
	return nil
}

// V2 replaces the semantic effort grant in RC55, so it retains proven V1
// efforts as well as any individually qualified additional levels.
func ZTAPIWorkbenchGenerationEffortsV2(publicModel string, e ZTAPIWorkbenchExecution) []string {
	base := ZTAPIWorkbenchGenerationEfforts(publicModel, e)
	if len(base) == 0 {
		return nil
	}
	evidence, ok := workbenchResponseEffortReceipt(publicModel, e)
	if !ok || len(evidence.extra) == 0 {
		return base
	}
	// Ordering is the desktop client's effort vocabulary.
	efforts := append(append([]string(nil), base...), evidence.extra...)
	out := make([]string, 0, len(efforts))
	for _, level := range []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"} {
		for _, effort := range efforts {
			if effort == level {
				out = append(out, level)
				break
			}
		}
	}
	return out
}
