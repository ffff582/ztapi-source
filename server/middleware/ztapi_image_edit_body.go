package middleware

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const (
	ztapiLegacyImageEditBodyLimit = 32 << 20
	// The sealed contract allows 100 MiB of files; reserve space for fields and framing.
	ztapiMultiRefImageEditBodyLimit = 101 << 20
	ztapiImageEditUploadByteBudget  = 1 << 30
	ztapiImageEditUploadSlots       = 16
)

var (
	ztapiImageEditUploads       ztapiImageEditUploadLimiter
	errZTAPIImageEditUploadBusy = errors.New("image edit upload capacity is full")
)

type ztapiImageEditUploadLimiter struct {
	mu       sync.Mutex
	active   int
	reserved int64
}

// One request can retain both its raw body and a parsed copy of its files.
type ztapiImageEditUpload struct {
	limiter *ztapiImageEditUploadLimiter
	body    int64
	limit   int64
}

func (limiter *ztapiImageEditUploadLimiter) acquire(declared, limit int64) (*ztapiImageEditUpload, error) {
	if declared <= 0 || declared > limit {
		declared = limit
	}
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if limiter.active >= ztapiImageEditUploadSlots || 2*declared > ztapiImageEditUploadByteBudget-limiter.reserved {
		return nil, errZTAPIImageEditUploadBusy
	}
	limiter.active++
	limiter.reserved += 2 * declared
	return &ztapiImageEditUpload{limiter: limiter, body: declared, limit: limit}, nil
}

func (upload *ztapiImageEditUpload) cover(size int64) error {
	if size > upload.limit {
		return common.ErrRequestBodyTooLarge
	}
	if size <= upload.body {
		return nil
	}
	// Content-Length can describe the compressed wire body. Account for any
	// extra decoded bytes before writing them, not after creating the sidecar.
	limiter := upload.limiter
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	additional := 2 * (size - upload.body)
	if additional > ztapiImageEditUploadByteBudget-limiter.reserved {
		return errZTAPIImageEditUploadBusy
	}
	limiter.reserved += additional
	upload.body = size
	return nil
}

func (upload *ztapiImageEditUpload) release() {
	limiter := upload.limiter
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	limiter.reserved -= 2 * upload.body
	limiter.active--
}

func admitZTAPIImageEditUpload(c *gin.Context) (*ztapiImageEditUpload, error) {
	if err := c.Request.Context().Err(); err != nil {
		return nil, err
	}
	limit := int64(ztapiMultiRefImageEditBodyLimit)
	if maxMB := constant.MaxRequestBodyMB; maxMB > 0 && maxMB < ztapiMultiRefImageEditBodyLimit>>20 {
		limit = int64(maxMB) << 20
	}
	declared := c.Request.ContentLength
	if storage := cachedZTAPIImageEditBody(c); storage != nil {
		declared = storage.Size()
	}
	return ztapiImageEditUploads.acquire(declared, limit)
}

func abortZTAPIImageEditUpload(c *gin.Context, err error) {
	if errors.Is(err, errZTAPIImageEditUploadBusy) {
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": types.OpenAIError{
			Message: common.MessageWithRequestId("Image edit upload capacity is full.", c.GetString(common.RequestIdKey)),
			Type:    "rate_limit_error",
			Code:    "image_edit_upload_busy",
		}})
		return
	}
	status := http.StatusBadRequest
	if common.IsRequestBodyTooLargeError(err) {
		status = http.StatusRequestEntityTooLarge
	}
	abortZTAPIYunxinImageEdit(c, status, "Invalid image edit multipart body or request body exceeds the allowed size.")
}

func isZTAPICanonicalImageEdit(c *gin.Context) bool {
	return c.Request.Method == http.MethodPost && c.Request.URL.Path == "/v1/images/edits" &&
		(c.FullPath() == "/v1/images/edits" || c.FullPath() == "/pg/images/edits")
}

func hasZTAPIYunxinMultiRefPublication(snapshot *relaycommon.ZTAPIPublicationSnapshot) bool {
	return snapshot != nil && snapshot.Modality == "image" && snapshot.PricePolicy == types.ZTAPIYunxinImagePolicy20261211 &&
		snapshot.ImageProtocolContract != nil && snapshot.ImageProtocolContract.ProviderModel == snapshot.SourceModel &&
		types.IsZTAPIYunxinImageMultiRefProtocol20261211(*snapshot.ImageProtocolContract)
}

type ztapiImageEditDiskBody struct {
	*os.File
	size int64
}

func (body *ztapiImageEditDiskBody) Size() int64  { return body.size }
func (body *ztapiImageEditDiskBody) IsDisk() bool { return true }
func (body *ztapiImageEditDiskBody) Bytes() ([]byte, error) {
	return io.ReadAll(io.NewSectionReader(body.File, 0, body.size))
}

func (body *ztapiImageEditDiskBody) Close() error {
	return errors.Join(body.File.Close(), os.Remove(body.File.Name()))
}

type ztapiImageEditSpoolWriter struct {
	ctx    context.Context
	body   *ztapiImageEditDiskBody
	upload *ztapiImageEditUpload
}

func (writer ztapiImageEditSpoolWriter) Write(p []byte) (int, error) {
	if err := writer.ctx.Err(); err != nil {
		return 0, err
	}
	if err := writer.upload.cover(writer.body.size + int64(len(p))); err != nil {
		return 0, err
	}
	n, err := writer.body.File.Write(p)
	writer.body.size += int64(n)
	return n, err
}

func cachedZTAPIImageEditBody(c *gin.Context) common.BodyStorage {
	value, _ := c.Get(common.KeyBodyStorage)
	storage, _ := value.(common.BodyStorage)
	return storage
}

func prepareZTAPIImageEditForm(c *gin.Context, upload *ztapiImageEditUpload) (int64, error) {
	_, params, err := mime.ParseMediaType(c.Request.Header.Get("Content-Type"))
	if err != nil || params["boundary"] == "" {
		return 0, errors.New("image edit requires a valid multipart boundary")
	}
	ctx := c.Request.Context()
	storage := cachedZTAPIImageEditBody(c)
	if storage == nil {
		_, file, err := common.CreateDiskCacheFile(common.DiskCacheTypeBody)
		if err != nil {
			return 0, err
		}
		body := &ztapiImageEditDiskBody{File: file}
		defer c.Request.Body.Close()
		spool := ztapiImageEditSpoolWriter{ctx: ctx, body: body, upload: upload}
		if _, err := io.Copy(spool, io.LimitReader(c.Request.Body, upload.limit+1)); err != nil {
			_ = body.Close()
			return 0, err
		}
		storage = body
		c.Set(common.KeyBodyStorage, storage)
	}
	if err := upload.cover(storage.Size()); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if _, err := storage.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	// Parse from storage once and spill references beyond a small memory budget.
	form, err := multipart.NewReader(storage, params["boundary"]).ReadForm(1 << 20)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		_ = form.RemoveAll()
		return 0, err
	}
	if _, err := storage.Seek(0, io.SeekStart); err != nil {
		_ = form.RemoveAll()
		return 0, err
	}
	c.Request.Body = io.NopCloser(storage)
	c.Request.MultipartForm = form
	c.Request.PostForm = url.Values(form.Value)
	return storage.Size(), nil
}
