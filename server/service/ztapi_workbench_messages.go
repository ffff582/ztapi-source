package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const ztapiWorkbenchMessagesWireLimit = ZTAPIWorkbenchMaxWire

var ztapiWorkbenchLocalTool = regexp.MustCompile(`^mcp__ztapi_[a-zA-Z0-9_]{1,52}$`)
var ztapiWorkbenchToolID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

type workbenchMessagesCache struct {
	Type string `json:"type"`
	TTL  string `json:"ttl,omitempty"`
}

func (c *workbenchMessagesCache) valid() bool {
	return c == nil || c.Type == "ephemeral" && (c.TTL == "" || c.TTL == "5m" || c.TTL == "1h")
}

type workbenchMessagesBlock struct {
	Type      string                  `json:"type"`
	Text      *string                 `json:"text,omitempty"`
	ID        string                  `json:"id,omitempty"`
	Name      string                  `json:"name,omitempty"`
	Input     map[string]any          `json:"input,omitempty"`
	ToolUseID string                  `json:"tool_use_id,omitempty"`
	Content   json.RawMessage         `json:"content,omitempty"`
	IsError   *bool                   `json:"is_error,omitempty"`
	Cache     *workbenchMessagesCache `json:"cache_control,omitempty"`
	Thinking  *string                 `json:"thinking,omitempty"`
	Signature *string                 `json:"signature,omitempty"`
	Data      *string                 `json:"data,omitempty"`
}

func workbenchMessagesThinkingKeys(part map[string]json.RawMessage, kind string) bool {
	switch kind {
	case "thinking":
		return workbenchImageObjectFields(part, "type", "thinking", "signature")
	case "redacted_thinking":
		return workbenchImageObjectFields(part, "type", "data")
	default:
		return part["thinking"] == nil && part["signature"] == nil && part["data"] == nil
	}
}

func workbenchMessagesText(raw json.RawMessage) bool {
	var text string
	if len(raw) > 0 && raw[0] == '"' && common.Unmarshal(raw, &text) == nil {
		return true
	}
	var parts []struct {
		Type  string                  `json:"type"`
		Text  *string                 `json:"text"`
		Cache *workbenchMessagesCache `json:"cache_control,omitempty"`
	}
	if !decodeWorkbenchWire(raw, &parts) || len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		if part.Type != "text" || part.Text == nil || !part.Cache.valid() {
			return false
		}
	}
	return true
}

// ZTAPIWorkbenchMessagesOutput validates wire shape, not the selected route.
func ZTAPIWorkbenchMessagesOutput(data []byte, expectedModel string) (int, error) {
	output, _, err := workbenchMessagesWire(data, expectedModel, nil)
	return output, err
}

func workbenchMessagesWire(data []byte, expectedModel string, generation *workbenchGenerationWire) (int, bool, error) {
	if len(data) > ztapiWorkbenchMessagesWireLimit || !utf8.Valid(data) || !workbenchExactTextWireKeys(data, true) {
		return 0, false, model.ErrZTAPISettlementInvalid
	}
	return workbenchMessagesOutput(data, expectedModel, generation)
}

func workbenchMessagesOutput(data []byte, expectedModel string, generation *workbenchGenerationWire) (int, bool, error) {
	var body struct {
		Model        string          `json:"model"`
		MaxTokens    int             `json:"max_tokens"`
		Stream       bool            `json:"stream"`
		Thinking     json.RawMessage `json:"thinking,omitempty"`
		OutputConfig json.RawMessage `json:"output_config,omitempty"`
		System       json.RawMessage `json:"system,omitempty"`
		Messages     []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description,omitempty"`
			InputSchema map[string]any `json:"input_schema"`
		} `json:"tools,omitempty"`
	}
	invalid := model.ErrZTAPISettlementInvalid
	if !decodeWorkbenchWire(data, &body) ||
		body.Model == "" || body.Model != expectedModel || !body.Stream || body.MaxTokens < 1 || body.MaxTokens > model.ZTAPIWorkbenchMaxOutput ||
		!generation.thinking(body.Thinking, body.OutputConfig, body.MaxTokens) ||
		len(body.Messages) == 0 || len(body.Messages) > 1024 || len(body.Tools) > 192 || len(body.System) > 0 && !workbenchMessagesText(body.System) {
		return 0, false, invalid
	}
	tools := make(map[string]bool, len(body.Tools))
	for _, tool := range body.Tools {
		if !ztapiWorkbenchLocalTool.MatchString(tool.Name) || tools[tool.Name] || tool.InputSchema["type"] != "object" {
			return 0, false, invalid
		}
		tools[tool.Name] = true
	}
	ids := make(map[string]bool)
	thinking := false
	for _, message := range body.Messages {
		if message.Role != "user" && message.Role != "assistant" {
			return 0, false, invalid
		}
		if workbenchMessagesText(message.Content) {
			continue
		}
		var blocks []workbenchMessagesBlock
		if !decodeWorkbenchWire(message.Content, &blocks) || len(blocks) == 0 {
			return 0, false, invalid
		}
		for _, block := range blocks {
			if !block.Cache.valid() {
				return 0, false, invalid
			}
			switch block.Type {
			case "text":
				if block.Text == nil || block.ID != "" || block.Name != "" || block.Input != nil || block.ToolUseID != "" || len(block.Content) != 0 || block.IsError != nil {
					return 0, false, invalid
				}
			case "tool_use":
				_, seen := ids[block.ID]
				if message.Role != "assistant" || block.Text != nil || !ztapiWorkbenchToolID.MatchString(block.ID) || seen || !tools[block.Name] ||
					block.Input == nil || block.ToolUseID != "" || len(block.Content) != 0 || block.IsError != nil {
					return 0, false, invalid
				}
				ids[block.ID] = true
			case "tool_result":
				if message.Role != "user" || block.Text != nil || block.ID != "" || block.Name != "" || block.Input != nil ||
					!ids[block.ToolUseID] || !workbenchMessagesText(block.Content) {
					return 0, false, invalid
				}
				ids[block.ToolUseID] = false
			case "thinking":
				if message.Role != "assistant" || block.Thinking == nil || block.Signature == nil || strings.TrimSpace(*block.Signature) == "" {
					return 0, false, invalid
				}
				thinking = true
			case "redacted_thinking":
				if message.Role != "assistant" || block.Data == nil || strings.TrimSpace(*block.Data) == "" {
					return 0, false, invalid
				}
				thinking = true
			default:
				return 0, false, invalid
			}
		}
	}
	return body.MaxTokens, thinking, nil
}

// The signature can bind the conversation prefix as well as the block. Hash
// the validated transcript, ignoring only JSON layout and envelope controls.
func workbenchMessagesReplayDigest(data []byte, thinking bool) ([sha256.Size]byte, error) {
	if !thinking {
		return [sha256.Size]byte{}, nil
	}
	var transcript map[string]any
	if err := common.DecodeJsonStrict(bytes.NewReader(data), &transcript); err != nil {
		return [sha256.Size]byte{}, err
	}
	delete(transcript, "model")
	delete(transcript, "max_tokens")
	delete(transcript, "stream")
	delete(transcript, "output_config")
	delete(transcript, "thinking")
	encoded, err := common.Marshal(transcript)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(encoded), nil
}
