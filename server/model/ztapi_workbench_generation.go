package model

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
