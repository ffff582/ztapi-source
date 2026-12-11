package middleware

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func isZTAPIYunxinImageClientRequest(c *gin.Context) bool {
	path := c.Request.URL.Path
	return c.Request.Method == http.MethodPost && c.FullPath() == path && (path == "/v1/images/generations" || path == "/v1/images/edits") &&
		c.GetInt("token_id") > 0 && !strings.HasPrefix(c.GetString("token_name"), model.ZTAPIWorkbenchImageKeyPrefix)
}

func abortZTAPIYunxinImageClientRequest(c *gin.Context, fullTier bool) {
	message := "Use a published model and a non-empty prompt. Only n=1, size=1024x1024, quality=low, b64_json/png is supported; streaming and other options are not supported."
	if fullTier {
		message = "Use a published model and a non-empty prompt. Supported: n=1, size=1024x1024/1024x1536/1536x1024, quality=low/medium/high, b64_json/png. Streaming is not supported."
	}
	abortZTAPIYunxinImageEdit(c, http.StatusBadRequest, message)
}

func abortZTAPIYunxinImageEdit(c *gin.Context, status int, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": types.OpenAIError{
		Message: common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)),
		Type:    "invalid_request_error", Code: types.ErrorCodeInvalidRequest,
	}})
}

func ztapiYunxinImageEditHelp(edit *types.ZTAPIImageEditEndpointContract) string {
	return fmt.Sprintf("Edits require 1 to %d reference files using only image or only image[] (%s, %d MiB each, %d MiB total). Use a non-empty prompt and n=1; masks and streaming are not supported.",
		edit.MaxInputFiles, strings.Join(edit.AllowedMimeTypes, ", "), edit.MaxInputBytes>>20, edit.MaxTotalInputBytes>>20)
}

func normalizeZTAPIYunxinImageClientBody(c *gin.Context, requestedModel, canonicalModel string, fullTier bool) bool {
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
			request.Size = normalizeZTAPIYunxinImageSize(*value, fullTier)
			if request.Size == "" {
				return false
			}
		case "quality":
			request.Quality = normalizeZTAPIYunxinImageQuality(*value, fullTier)
			if request.Quality == "" {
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

func normalizeZTAPIYunxinImageSize(value string, fullTier bool) string {
	switch value {
	case "auto", "1024x1024":
		return "1024x1024"
	case "1024x1792", "1024x1536":
		if fullTier {
			return "1024x1536"
		}
	case "1792x1024", "1536x1024":
		if fullTier {
			return "1536x1024"
		}
	}
	return ""
}

func normalizeZTAPIYunxinImageQuality(value string, fullTier bool) string {
	switch value {
	case "auto", "low":
		return "low"
	case "standard":
		if !fullTier {
			return "low"
		}
		return "medium"
	case "medium":
		if fullTier {
			return "medium"
		}
	case "hd", "high":
		if fullTier {
			return "high"
		}
	}
	return ""
}

func normalizeZTAPIYunxinImageEdit(c *gin.Context, requestedModel, canonicalModel string, maxFiles int) *multipart.Form {
	if c.ContentType() != gin.MIMEMultipartPOSTForm {
		return nil
	}
	form := c.Request.MultipartForm
	owned := form == nil
	if owned {
		var err error
		form, err = common.ParseMultipartFormReusable(c)
		if err != nil {
			return nil
		}
	}
	accepted := false
	defer func() {
		if owned && !accepted {
			_ = form.RemoveAll()
		}
	}()
	values := url.Values{"model": {canonicalModel}, "n": {"1"}, "size": {"1024x1024"}, "quality": {"low"}}
	for key, options := range form.Value {
		if len(options) != 1 {
			return nil
		}
		value := options[0]
		switch key {
		case "model":
			if value != requestedModel {
				return nil
			}
		case "prompt":
			values.Set(key, value)
		case "n":
			if value != "1" {
				return nil
			}
		case "size":
			values.Set(key, normalizeZTAPIYunxinImageSize(value, true))
		case "quality":
			values.Set(key, normalizeZTAPIYunxinImageQuality(value, true))
		case "response_format":
			if value != "b64_json" {
				return nil
			}
		case "user":
		default:
			return nil
		}
	}
	if len(form.Value["model"]) != 1 || strings.TrimSpace(values.Get("prompt")) == "" || values.Get("size") == "" || values.Get("quality") == "" || len(form.File) != 1 {
		return nil
	}
	for key, files := range form.File {
		if (key != "image" && key != "image[]") || len(files) < 1 || len(files) > maxFiles {
			return nil
		}
		if key == "image[]" {
			delete(form.File, key)
			form.File["image"] = files
		}
		break
	}
	// Keep the original file handle; admission validates it and relay rebuilds the upstream body.
	form.Value = values
	c.Request.MultipartForm = form
	c.Request.PostForm = values
	accepted = true
	return form
}
