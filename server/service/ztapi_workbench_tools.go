package service

import (
	"bytes"
	"encoding/json"
	"regexp"

	"github.com/QuantumNous/new-api/common"
)

var workbenchFunctionName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var workbenchCallID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type workbenchFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	Strict      *bool           `json:"strict"`
	Arguments   *string         `json:"arguments"`
}

func workbenchToolChoice(choice string) bool {
	return choice == "" || choice == "auto" || choice == "none" || choice == "required"
}

func workbenchObject(raw []byte) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 1 && raw[0] == '{' && json.Valid(raw)
}

func workbenchToolDeclarations(raw json.RawMessage, responses bool) bool {
	if len(raw) == 0 {
		return true
	}
	var tools []struct {
		Type string `json:"type"`
		workbenchFunction
		Function *workbenchFunction `json:"function"`
	}
	if !decodeWorkbenchWire(raw, &tools) || tools == nil || len(tools) > 192 {
		return false
	}
	seen := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if tool.Type != "function" {
			return false
		}
		f := &tool.workbenchFunction
		if !responses {
			if tool.Function == nil || f.Name != "" || f.Arguments != nil || f.Strict != nil || len(f.Parameters) != 0 || f.Description != "" {
				return false
			}
			f = tool.Function
		} else if tool.Function != nil {
			return false
		}
		if !workbenchFunctionName.MatchString(f.Name) || seen[f.Name] || f.Arguments != nil || len(f.Description) > 16384 ||
			(len(f.Parameters) > 0 && !workbenchObject(f.Parameters)) {
			return false
		}
		seen[f.Name] = true
	}
	return true
}

func workbenchTextInputForBridge(raw json.RawMessage, responses, messagesBridge bool) bool {
	return workbenchToolHistory(raw, responses, messagesBridge, false)
}

// Validate the converted image blocks on the actual Chat wire. Project only
// those blocks before applying the existing text and tool-history checks.
func workbenchChatImageHistory(raw json.RawMessage, messagesBridge bool, images *workbenchImageTotals) bool {
	var messages []map[string]json.RawMessage
	if common.Unmarshal(raw, &messages) != nil || len(messages) == 0 || len(messages) > 1024 {
		return false
	}
	var userTurn int
	for _, message := range messages {
		if !workbenchImageObjectFields(message, "role", "content", "name", "tool_call_id", "tool_calls") {
			return false
		}
		user := workbenchImageString(message["role"]) == "user"
		turn := userTurn
		if user {
			userTurn++
		}
		if common.GetJsonType(message["content"]) != "array" {
			continue
		}
		var parts []json.RawMessage
		if common.Unmarshal(message["content"], &parts) != nil {
			return false
		}
		for j, raw := range parts {
			part := workbenchImageObject(raw, "type", "text", "cache_control", "image_url")
			if part == nil {
				return false
			}
			if workbenchImageString(part["type"]) != "image_url" {
				if part["image_url"] != nil {
					return false
				}
				continue
			}
			image := workbenchImageObject(part["image_url"], "url", "detail", "MimeType")
			// The legacy Claude converter's DTO serializes an empty MimeType.
			if image == nil || image["MimeType"] != nil && (!messagesBridge || !bytes.Equal(image["MimeType"], []byte(`""`))) ||
				!workbenchImageObjectFields(part, "type", "image_url") || !user ||
				!images.addDataURL(workbenchImageString(image["url"]), image["detail"], workbenchImagePart{chatUser: turn, chatPart: j}) {
				return false
			}
			parts[j] = json.RawMessage(`{"type":"text","text":""}`)
		}
		var err error
		message["content"], err = common.Marshal(parts)
		if err != nil {
			return false
		}
	}
	projected, err := common.Marshal(messages)
	return err == nil && images.count > 0 && workbenchTextInputForBridge(projected, false, messagesBridge)
}

func workbenchToolHistory(raw json.RawMessage, responses, messagesBridge, deepSeek bool) bool {
	if responses && workbenchText(raw, false) {
		return true
	}
	var messages []struct {
		Type       string          `json:"type"`
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		Summary    json.RawMessage `json:"summary"`
		Encrypted  json.RawMessage `json:"encrypted_content"`
		ID         string          `json:"id"`
		Status     string          `json:"status"`
		CallID     string          `json:"call_id"`
		Name       *string         `json:"name"`
		Arguments  *string         `json:"arguments"`
		Output     json.RawMessage `json:"output"`
		ChatCallID string          `json:"tool_call_id"`
		ChatCalls  []struct {
			Type     string            `json:"type"`
			ID       string            `json:"id"`
			Function workbenchFunction `json:"function"`
		} `json:"tool_calls"`
	}
	if !decodeWorkbenchWire(raw, &messages) || len(messages) == 0 || len(messages) > 1024 {
		return false
	}
	seen := make(map[string]bool)
	pending := make(map[string]string)
	add := func(id, name string, arguments *string) bool {
		if !workbenchCallID.MatchString(id) || !workbenchFunctionName.MatchString(name) || seen[id] || arguments == nil || !workbenchObject([]byte(*arguments)) {
			return false
		}
		seen[id], pending[id] = true, name
		return true
	}
	finish := func(id string, result json.RawMessage, name *string) bool {
		if pending[id] == "" || name != nil && *name != "" && (!messagesBridge || *name != pending[id]) || !workbenchText(result, true) {
			return false
		}
		delete(pending, id)
		return true
	}
	for _, msg := range messages {
		if (msg.Summary != nil || msg.Encrypted != nil) && (!responses || msg.Type != "reasoning") {
			return false
		}
		if msg.Status != "" && msg.Status != "completed" || msg.ID != "" && !workbenchCallID.MatchString(msg.ID) {
			return false
		}
		if responses {
			if msg.ChatCallID != "" || msg.ChatCalls != nil {
				return false
			}
			switch msg.Type {
			case "reasoning":
				if !deepSeek {
					return false
				}
				// Its shape was validated on the raw wire. It can occur between
				// calls, but never completes or otherwise changes a pending call.
				continue
			case "function_call":
				if msg.Role != "" || msg.Content != nil || msg.Output != nil || msg.Name == nil || !add(msg.CallID, *msg.Name, msg.Arguments) {
					return false
				}
				continue
			case "function_call_output":
				if msg.Role != "" || msg.Content != nil || msg.Name != nil && *msg.Name != "" || msg.Arguments != nil || !finish(msg.CallID, msg.Output, nil) {
					return false
				}
				continue
			case "", "message":
			default:
				return false
			}
		} else if msg.Type != "" || msg.ID != "" || msg.Status != "" {
			return false
		}
		if msg.CallID != "" || (msg.Name != nil && *msg.Name != "" && (responses || !messagesBridge || msg.Role != "tool")) || msg.Arguments != nil || msg.Output != nil {
			return false
		}
		if !responses && msg.Role == "tool" {
			if msg.ChatCalls != nil || !finish(msg.ChatCallID, msg.Content, msg.Name) {
				return false
			}
			continue
		}
		if msg.ChatCallID != "" || len(pending) != 0 {
			return false
		}
		switch msg.Role {
		case "system", "developer", "user", "assistant":
		default:
			return false
		}
		if !responses && msg.Role == "assistant" && len(msg.ChatCalls) > 0 && len(msg.ChatCalls) <= 192 {
			if !bytes.Equal(msg.Content, []byte("null")) && !workbenchTextWithCache(msg.Content, true, messagesBridge) {
				return false
			}
			for _, call := range msg.ChatCalls {
				f := call.Function
				if call.Type != "function" || f.Description != "" || f.Strict != nil || f.Parameters != nil || !add(call.ID, f.Name, f.Arguments) {
					return false
				}
			}
		} else if msg.ChatCalls != nil || !workbenchTextWithCache(msg.Content, true, messagesBridge) {
			return false
		}
	}
	return len(pending) == 0
}

func workbenchDeepSeekReasoningItem(item map[string]json.RawMessage) *ZTAPIWorkbenchWireRejection {
	if !workbenchImageObjectFields(item, "type", "id", "status", "summary", "content", "encrypted_content") {
		return rejectWorkbenchWire("input.reasoning", "unknown_field")
	}
	if item["id"] != nil && !workbenchCallID.MatchString(workbenchImageString(item["id"])) {
		return rejectWorkbenchWire("input.reasoning.id", "invalid_value")
	}
	if item["status"] != nil && workbenchImageString(item["status"]) != "completed" {
		return rejectWorkbenchWire("input.reasoning.status", "invalid_value")
	}
	if raw := item["encrypted_content"]; raw != nil {
		kind := common.GetJsonType(raw)
		if kind != "string" && kind != "null" {
			return rejectWorkbenchWire("input.reasoning.encrypted_content", "invalid_type")
		}
	}
	if !workbenchDeepSeekReasoningParts(item["content"], "reasoning_text", true) {
		return rejectWorkbenchWire("input.reasoning.content", "invalid_parts")
	}
	if item["summary"] != nil && !workbenchDeepSeekReasoningParts(item["summary"], "summary_text", false) {
		return rejectWorkbenchWire("input.reasoning.summary", "invalid_parts")
	}
	return nil
}

func workbenchDeepSeekReasoningParts(raw json.RawMessage, kind string, requireText bool) bool {
	var parts []json.RawMessage
	if common.GetJsonType(raw) != "array" || common.Unmarshal(raw, &parts) != nil {
		return false
	}
	var hasText bool
	for _, raw := range parts {
		part := workbenchImageObject(raw, "type", "text")
		if part == nil || workbenchImageString(part["type"]) != kind || common.GetJsonType(part["text"]) != "string" {
			return false
		}
		hasText = hasText || workbenchImageString(part["text"]) != ""
	}
	return !requireText || hasText
}
