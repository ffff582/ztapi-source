package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func isZTAPIYunxinImageClientRequest(c *gin.Context) bool {
	const path = "/v1/images/generations"
	return c.Request.Method == http.MethodPost && c.FullPath() == path && c.Request.URL.Path == path &&
		c.GetInt("token_id") > 0 && !strings.HasPrefix(c.GetString("token_name"), model.ZTAPIWorkbenchImageKeyPrefix)
}

func abortZTAPIYunxinImageClientRequest(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": types.OpenAIError{
		Message: common.MessageWithRequestId("Use a published model and a non-empty prompt. Only n=1, size=1024x1024, quality=low, b64_json/png is supported; streaming and other options are not supported.", c.GetString(common.RequestIdKey)),
		Type:    "invalid_request_error", Code: types.ErrorCodeInvalidRequest,
	}})
}

func normalizeZTAPIYunxinImageClientBody(c *gin.Context, requestedModel, canonicalModel string) bool {
	if c.ContentType() != gin.MIMEJSON {
		return false
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return false
	}
	raw, err := storage.Bytes()
	if err != nil || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil {
		return false
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(raw, &fields) != nil {
		return false
	}
	request := dto.ImageRequest{Model: canonicalModel, N: common.GetPointer(uint(1)), Size: "1024x1024", Quality: "low", ResponseFormat: "b64_json"}
	for key, raw := range fields {
		if key == "n" {
			var n uint
			if common.Unmarshal(raw, &n) != nil || n != 1 {
				return false
			}
			continue
		}
		if key == "stream" {
			var stream *bool
			if common.Unmarshal(raw, &stream) != nil || stream == nil || *stream {
				return false
			}
			continue
		}
		var value *string
		if common.Unmarshal(raw, &value) != nil || value == nil {
			return false
		}
		switch key {
		case "model":
			if *value != requestedModel {
				return false
			}
		case "prompt":
			request.Prompt = *value
		case "size":
			if *value != request.Size && *value != "auto" {
				return false
			}
		case "quality":
			if *value != request.Quality && *value != "auto" && *value != "standard" {
				return false
			}
		case "response_format":
			if *value != request.ResponseFormat {
				return false
			}
		case "user":
		case "style":
			if *value != "vivid" && *value != "natural" {
				return false
			}
		case "output_format":
			if *value != "png" {
				return false
			}
		case "background", "moderation":
			if *value != "auto" {
				return false
			}
		default:
			return false
		}
	}
	if _, present := fields["model"]; !present || strings.TrimSpace(request.Prompt) == "" {
		return false
	}
	normalized, err := common.Marshal(request)
	if err != nil {
		return false
	}
	updated, err := common.CreateBodyStorage(normalized)
	if err != nil {
		return false
	}
	// Both the DTO decoder and the frozen admission read this request storage.
	c.Set(common.KeyRequestBody, nil)
	c.Set(common.KeyBodyStorage, updated)
	c.Request.Body = io.NopCloser(updated)
	c.Request.ContentLength = int64(len(normalized))
	_ = storage.Close()
	return true
}
