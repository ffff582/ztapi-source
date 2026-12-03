package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
)

var workbenchImageReceipt = regexp.MustCompile(`^[a-f0-9]{64}$`)

const (
	ZTAPIWorkbenchMaxImageCount        = 3
	ZTAPIWorkbenchMaxImageDecodedBytes = 4 * 1024 * 1024
	// A separately padded base64 string can add up to four bytes over encoding
	// the combined payload. The protocol's original non-image cap also applies.
	ztapiWorkbenchMaxImageBase64 = 4 * ((ZTAPIWorkbenchMaxImageDecodedBytes+2)/3 + ZTAPIWorkbenchMaxImageCount - 1)
	ZTAPIWorkbenchMaxImageWire   = ZTAPIWorkbenchMaxWire + ztapiWorkbenchMaxImageBase64
	// Outer JSON ceiling accounts for the single image payload and up to two
	// text-sized wire envelopes. The reserve stage rules still apply.
	ZTAPIWorkbenchMaxImageReserveBody = ztapiWorkbenchMaxImageBase64 + 6*2*ZTAPIWorkbenchMaxWire + 8192
)

// ZTAPIWorkbenchImageCapability must be resolved by trusted route policy, never
// request JSON. The token bound must cover all accepted dimensions and detail
// modes on the pinned route, with image usage included in ordinary input tokens.
type ZTAPIWorkbenchImageCapability struct {
	PublicModel            string
	SourceModel            string
	Protocol               types.RelayFormat
	MaxInputTokensPerImage int
}

// ZTAPIWorkbenchImageAuthorization describes the exact validated request. Its
// native bounds are for a hash-bound hold, never an unbound continuation.
// OutboundBytes describes this wire only; it is not an allowance for rewrites.
type ZTAPIWorkbenchImageAuthorization struct {
	model.ZTAPIWorkbenchNativeBounds
	ReservedQuota     int64
	ImageCount        int
	ImageDecodedBytes int
}

func ZTAPIWorkbenchNativeSonnetMessages(ctx context.Context, snapshot *relaycommon.ZTAPIPublicationSnapshot) bool {
	execution, ok := model.ZTAPIWorkbenchExecutionFromContext(ctx)
	return ok && execution.UsesNativeSonnetMessages() && snapshot != nil &&
		snapshot.PublicName == model.ZTAPIWorkbenchNativeSonnetModel && snapshot.SourceModel == execution.SourceModel &&
		len(snapshot.AllowedChannelIDs) == 1 && snapshot.AllowedChannelIDs[0] == model.ZTAPIWorkbenchNativeSonnetChannel &&
		execution.PriceSourceID == snapshot.PriceSourceID && execution.PriceSourceVersion == snapshot.PriceSourceVersion
}

// ZTAPIWorkbenchImageCapabilityForContext resolves only pinned native
// execution capabilities. Converted routes cannot opt in by parsing images.
func ZTAPIWorkbenchImageCapabilityForContext(ctx context.Context, snapshot *relaycommon.ZTAPIPublicationSnapshot, protocol types.RelayFormat) (ZTAPIWorkbenchImageCapability, bool) {
	execution, ok := model.ZTAPIWorkbenchExecutionFromContext(ctx)
	if !ok || !execution.UsesInlineImages() || execution.Role != "project" ||
		execution.UpstreamModel == "" || !workbenchImageReceipt.MatchString(execution.ReceiptSHA256) ||
		(execution.ImageProbeBodySHA256 == "" && (!workbenchImageReceipt.MatchString(execution.ImageReceiptSHA256) || execution.ImageReceiptSHA256 == execution.ReceiptSHA256) ||
			execution.ImageProbeBodySHA256 != "" && (!workbenchImageReceipt.MatchString(execution.ImageProbeBodySHA256) || execution.ImageReceiptSHA256 != "")) ||
		snapshot == nil || len(snapshot.AllowedChannelIDs) != 1 || execution.SourceModel != snapshot.SourceModel || execution.PriceSourceID != snapshot.PriceSourceID ||
		execution.PriceSourceVersion != snapshot.PriceSourceVersion {
		return ZTAPIWorkbenchImageCapability{}, false
	}
	if execution.UsesNativeSonnetMessages() {
		if protocol != types.RelayFormatClaude || !ZTAPIWorkbenchNativeSonnetMessages(ctx, snapshot) {
			return ZTAPIWorkbenchImageCapability{}, false
		}
	} else if protocol != types.RelayFormatOpenAIResponses {
		return ZTAPIWorkbenchImageCapability{}, false
	}
	return ZTAPIWorkbenchImageCapability{PublicModel: snapshot.PublicName, SourceModel: snapshot.SourceModel,
		Protocol: protocol, MaxInputTokensPerImage: execution.MaxInputTokensPerImage}, true
}

// ZTAPIWorkbenchAuthorizeImageWire validates an embedded-image request and
// quotes its frozen token prices. It neither writes a hold nor dispatches.
func ZTAPIWorkbenchAuthorizeImageWire(data []byte, snapshot *relaycommon.ZTAPIPublicationSnapshot, protocol types.RelayFormat, capability ZTAPIWorkbenchImageCapability) (ZTAPIWorkbenchImageAuthorization, error) {
	auth, _, err := authorizeWorkbenchImageWire(data, snapshot, protocol, capability)
	return auth, err
}

func authorizeWorkbenchImageWire(data []byte, snapshot *relaycommon.ZTAPIPublicationSnapshot, protocol types.RelayFormat, capability ZTAPIWorkbenchImageCapability) (ZTAPIWorkbenchImageAuthorization, workbenchImageTotals, error) {
	var result ZTAPIWorkbenchImageAuthorization
	var images workbenchImageTotals
	invalid := model.ErrZTAPISettlementInvalid
	if snapshot == nil || capability.PublicModel == "" || capability.PublicModel != snapshot.PublicName ||
		capability.SourceModel == "" || capability.SourceModel != snapshot.SourceModel || capability.Protocol != protocol ||
		capability.MaxInputTokensPerImage < 1 || capability.MaxInputTokensPerImage > model.ZTAPIWorkbenchMaxInputTokensPerImage {
		return result, images, invalid
	}
	images, output, err := inspectWorkbenchImageWire(data, snapshot.PublicName, protocol)
	if err != nil {
		return result, images, err
	}
	imageTokens := images.count * capability.MaxInputTokensPerImage
	quota, err := workbenchQuote(snapshot, len(data)-images.encodedBytes, output, imageTokens)
	if err != nil {
		return result, images, err
	}
	return ZTAPIWorkbenchImageAuthorization{
		ZTAPIWorkbenchNativeBounds: model.ZTAPIWorkbenchNativeBounds{
			BodySHA256: common.HashZTAPIKey(string(data)), OutboundBytes: len(data), MaxOutput: output, ImageInputTokens: imageTokens,
		},
		ReservedQuota:     quota,
		ImageCount:        images.count,
		ImageDecodedBytes: images.decodedBytes,
	}, images, nil
}

func inspectWorkbenchImageWire(data []byte, expectedModel string, protocol types.RelayFormat) (workbenchImageTotals, int, error) {
	var images workbenchImageTotals
	invalid := model.ErrZTAPISettlementInvalid
	if protocol != types.RelayFormatClaude && protocol != types.RelayFormatOpenAIResponses {
		return images, 0, invalid
	}
	// Bound recursion in the shared duplicate-member scanner before it walks
	// the JSON, including opaque tool schemas and arguments.
	if len(data) > ZTAPIWorkbenchMaxImageWire || !utf8.Valid(data) || !workbenchImageWireDepthOK(data) ||
		common.RejectDuplicateJsonObjectMembers(bytes.NewReader(data)) != nil {
		return images, 0, invalid
	}
	messages := protocol == types.RelayFormatClaude
	projected, projectionErr := images.project(data, messages, nil)
	maxNonImage := ZTAPIWorkbenchMaxWire
	if messages {
		maxNonImage = ztapiWorkbenchMessagesWireLimit
	}
	nonImage := len(data) - images.encodedBytes
	if projectionErr != nil || images.count == 0 || nonImage > maxNonImage {
		return images, 0, invalid
	}
	if messages {
		output, err := workbenchMessagesOutput(projected, expectedModel)
		return images, output, err
	}
	body, err := workbenchResponsesOutput(projected, expectedModel, false)
	return images, body.Output, err
}

type workbenchImagePart struct {
	digest [sha256.Size]byte
	mime   string
	detail string
	item   int
	part   int
}

type workbenchImageTotals struct {
	count        int
	decodedBytes int
	encodedBytes int
	parts        [ZTAPIWorkbenchMaxImageCount]workbenchImagePart
}

func (total *workbenchImageTotals) add(mime, encoded string, part workbenchImagePart) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/webp":
	default:
		return false
	}
	remaining := ZTAPIWorkbenchMaxImageDecodedBytes - total.decodedBytes
	if total.count == ZTAPIWorkbenchMaxImageCount || remaining == 0 || len(encoded) == 0 ||
		len(encoded) > base64.StdEncoding.EncodedLen(remaining) || strings.ContainsAny(encoded, "\r\n") {
		return false
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(decoded) > remaining || !validWorkbenchRaster(mime, decoded) {
		return false
	}
	part.digest, part.mime = sha256.Sum256(decoded), mime
	total.parts[total.count] = part
	total.count++
	total.decodedBytes += len(decoded)
	total.encodedBytes += len(encoded)
	return true
}

// Project recognized image blocks to empty text only for the existing
// validators. No projected bytes are hashed, priced as wire, or dispatched.
func (total *workbenchImageTotals) project(data []byte, messages bool, deepSeekReplay *bool) ([]byte, *ZTAPIWorkbenchWireRejection) {
	inputKey, textType := "input", "input_text"
	fields := []string{"model", "input", "instructions", "stream", "store", "max_output_tokens", "tools", "tool_choice", "parallel_tool_calls", "prompt_cache_key"}
	toolFields := []string{"type", "name", "description", "parameters", "strict", "arguments", "function"}
	messageFields := []string{"type", "role", "content", "id", "status", "call_id", "name", "arguments", "output", "tool_call_id", "tool_calls"}
	if messages {
		inputKey, textType = "messages", "text"
		fields = []string{"model", "max_tokens", "stream", "system", "messages", "tools"}
		toolFields = []string{"name", "description", "input_schema"}
		messageFields = []string{"role", "content"}
	}
	body := workbenchImageObject(data, fields...)
	if body == nil {
		return nil, rejectWorkbenchWire("wire", "invalid_object")
	}
	if !workbenchImageObjectArray(body["tools"], toolFields...) {
		return nil, rejectWorkbenchWire("tools", "unknown_field")
	}
	if messages && !workbenchImageTextKeys(body["system"], true) {
		return nil, rejectWorkbenchWire("system", "invalid_parts")
	}
	if total == nil && !messages && common.GetJsonType(body[inputKey]) == "string" {
		return data, nil
	}
	var items []json.RawMessage
	if common.Unmarshal(body[inputKey], &items) != nil || len(items) == 0 || !messages && len(items) > 128 {
		return nil, rejectWorkbenchWire(inputKey, "invalid_items")
	}
	for i, raw := range items {
		var item map[string]json.RawMessage
		if common.Unmarshal(raw, &item) != nil {
			return nil, rejectWorkbenchWire(inputKey, "invalid_item")
		}
		if !messages && workbenchImageString(item["type"]) == "reasoning" {
			if deepSeekReplay == nil {
				return nil, rejectWorkbenchWire("input.reasoning", "not_allowed")
			}
			if err := workbenchDeepSeekReasoningItem(item); err != nil {
				return nil, err
			}
			*deepSeekReplay = true
			continue
		}
		if !workbenchImageObjectFields(item, messageFields...) {
			return nil, rejectWorkbenchWire(inputKey, "unknown_field")
		}
		if !messages && !workbenchImageTextKeys(item["output"], false) {
			return nil, rejectWorkbenchWire("input.output", "invalid_parts")
		}
		if common.GetJsonType(item["content"]) != "array" {
			continue
		}
		var parts []json.RawMessage
		if common.Unmarshal(item["content"], &parts) != nil {
			return nil, rejectWorkbenchWire(inputKey+".content", "invalid_parts")
		}
		found := false
		for j, partRaw := range parts {
			fields := []string{"type", "text", "image_url", "detail"}
			if messages {
				fields = []string{"type", "text", "id", "name", "input", "tool_use_id", "content", "is_error", "cache_control", "source"}
			}
			part := workbenchImageObject(partRaw, fields...)
			if part == nil {
				return nil, rejectWorkbenchWire(inputKey+".content", "unknown_field")
			}
			kind := workbenchImageString(part["type"])
			if messages && kind == "image" || !messages && kind == "input_image" {
				if total == nil || workbenchImageString(item["role"]) != "user" || !total.addPart(part, messages, workbenchImagePart{item: i, part: j}) {
					return nil, rejectWorkbenchWire(inputKey+".content", "image_not_allowed")
				}
				parts[j] = json.RawMessage(`{"type":"` + textType + `","text":""}`)
				found = true
			} else if messages && (part["source"] != nil || !workbenchImageTextKeys(part["content"], true) ||
				!workbenchImageCacheKeys(part["cache_control"])) {
				return nil, rejectWorkbenchWire(inputKey+".content", "invalid_parts")
			}
		}
		if found {
			var err error
			item["content"], err = common.Marshal(parts)
			if err != nil {
				return nil, rejectWorkbenchWire(inputKey+".content", "invalid_parts")
			}
			items[i], err = common.Marshal(item)
			if err != nil {
				return nil, rejectWorkbenchWire(inputKey, "invalid_item")
			}
		}
	}
	if total == nil {
		return data, nil
	}
	input, err := common.Marshal(items)
	if err != nil {
		return nil, rejectWorkbenchWire(inputKey, "invalid_items")
	}
	body[inputKey] = input
	projected, err := common.Marshal(body)
	if err != nil {
		return nil, rejectWorkbenchWire("wire", "invalid_object")
	}
	return projected, nil
}

func workbenchExactTextWireKeys(data []byte, messages bool) bool {
	// The caller still checks duplicates, content and request controls. Exact
	// names here prevent an alias from hiding media behind harmless text.
	_, err := (*workbenchImageTotals)(nil).project(data, messages, nil)
	return err == nil
}

func (total *workbenchImageTotals) addPart(part map[string]json.RawMessage, messages bool, position workbenchImagePart) bool {
	if messages {
		if !workbenchImageObjectFields(part, "type", "source") {
			return false
		}
		source := workbenchImageObject(part["source"], "type", "media_type", "data")
		return workbenchImageString(source["type"]) == "base64" &&
			total.add(workbenchImageString(source["media_type"]), workbenchImageString(source["data"]), position)
	}
	if !workbenchImageObjectFields(part, "type", "image_url", "detail") {
		return false
	}
	if detail, exists := part["detail"]; exists {
		switch workbenchImageString(detail) {
		case "auto", "low", "high":
			position.detail = workbenchImageString(detail)
		default:
			return false
		}
	}
	uri, ok := strings.CutPrefix(workbenchImageString(part["image_url"]), "data:")
	mime, encoded, separator := strings.Cut(uri, ";base64,")
	return ok && separator && total.add(mime, encoded, position)
}

// Go's struct decoder accepts case-folded field names. Exact allowlists keep
// the image projection and the provider from interpreting different fields.
func workbenchImageObject(raw json.RawMessage, fields ...string) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	if common.Unmarshal(raw, &obj) != nil || !workbenchImageObjectFields(obj, fields...) {
		return nil
	}
	return obj
}

func workbenchImageObjectFields(obj map[string]json.RawMessage, fields ...string) bool {
	for key := range obj {
		if !slices.Contains(fields, key) {
			return false
		}
	}
	return obj != nil
}

func workbenchImageObjectArray(raw json.RawMessage, fields ...string) bool {
	if common.GetJsonType(raw) != "array" {
		return true // Non-array values are checked by the protocol validator.
	}
	var parts []json.RawMessage
	if common.Unmarshal(raw, &parts) != nil {
		return false
	}
	for _, part := range parts {
		if workbenchImageObject(part, fields...) == nil {
			return false
		}
	}
	return true
}

func workbenchImageTextKeys(raw json.RawMessage, messages bool) bool {
	if !messages {
		return workbenchImageObjectArray(raw, "type", "text")
	}
	if common.GetJsonType(raw) != "array" {
		return true
	}
	var parts []map[string]json.RawMessage
	if common.Unmarshal(raw, &parts) != nil {
		return false
	}
	for _, part := range parts {
		for key := range part {
			if key != "type" && key != "text" && key != "cache_control" {
				return false
			}
		}
		if !workbenchImageCacheKeys(part["cache_control"]) {
			return false
		}
	}
	return true
}

func workbenchImageCacheKeys(raw json.RawMessage) bool {
	return len(raw) == 0 || bytes.Equal(raw, []byte("null")) || workbenchImageObject(raw, "type", "ttl") != nil
}

func workbenchImageString(raw json.RawMessage) string {
	var value string
	_ = common.Unmarshal(raw, &value)
	return value
}

func workbenchImageWireDepthOK(data []byte) bool {
	var depth int
	var quoted, escaped bool
	for _, b := range data {
		if quoted {
			if escaped {
				escaped = false
			} else if b == '\\' {
				escaped = true
			} else if b == '"' {
				quoted = false
			}
			continue
		}
		switch b {
		case '"':
			quoted = true
		case '[', '{':
			depth++
			if depth > 64 {
				return false
			}
		case ']', '}':
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return depth == 0 && !quoted
}
