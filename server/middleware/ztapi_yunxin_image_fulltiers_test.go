package middleware

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIYunxinClientFullTierEditNormalization(t *testing.T) {
	for _, test := range []struct {
		name          string
		fields        map[string]string
		files         []string
		size, quality string
	}{
		{"minimal SDK", nil, []string{"image[]"}, "1024x1024", "low"},
		{"DALL-E portrait", map[string]string{"size": "1024x1792", "quality": "standard", "user": "sdk", "response_format": "b64_json"}, []string{"image"}, "1024x1536", "medium"},
		{"DALL-E landscape", map[string]string{"size": "1792x1024", "quality": "hd"}, []string{"image[]"}, "1536x1024", "high"},
		{"mask", nil, []string{"image", "mask"}, "", ""},
		{"two reference images", nil, []string{"image[]", "image[]"}, "", ""},
		{"both file spellings", nil, []string{"image", "image[]"}, "", ""},
		{"unsupported format", map[string]string{"response_format": "url"}, []string{"image"}, "", ""},
		{"unsupported count", map[string]string{"n": "2"}, []string{"image"}, "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			var payload bytes.Buffer
			writer := multipart.NewWriter(&payload)
			require.NoError(t, writer.WriteField("model", "zt-gpt-image-2"))
			require.NoError(t, writer.WriteField("prompt", "edit fixture"))
			for key, value := range test.fields {
				require.NoError(t, writer.WriteField(key, value))
			}
			for _, name := range test.files {
				f, err := writer.CreateFormFile(name, "fixture.png")
				require.NoError(t, err)
				_, err = f.Write([]byte("synthetic file header"))
				require.NoError(t, err)
			}
			require.NoError(t, writer.Close())
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &payload)
			c.Request.Header.Set("Content-Type", writer.FormDataContentType())
			form := normalizeZTAPIYunxinImageEdit(c, "zt-gpt-image-2", "zt-gp-image-2", 1)
			if test.size == "" {
				require.Nil(t, form)
				return
			}
			require.NotNil(t, form)
			defer form.RemoveAll()
			request, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
			require.NoError(t, err)
			require.Equal(t, "zt-gp-image-2", request.Model)
			require.Equal(t, "edit fixture", request.Prompt)
			require.Equal(t, test.size, request.Size)
			require.Equal(t, test.quality, request.Quality)
			require.Len(t, c.Request.MultipartForm.File["image"], 1)
			require.NotContains(t, form.Value, "response_format")
			require.NotContains(t, form.Value, "user")
		})
	}
}
