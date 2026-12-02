package controller

import (
	"bytes"
	"context"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// RelayZTAPIWorkbench is an opt-in entry for an authenticated, distributed
// Responses route. The existing public router does not register this handler.
func RelayZTAPIWorkbench(c *gin.Context) {
	relayZTAPIWorkbench(c, "/v1/responses", types.RelayFormatOpenAIResponses, "response.completed")
}

func RelayZTAPIWorkbenchMessages(c *gin.Context) {
	relayZTAPIWorkbench(c, "/v1/messages", types.RelayFormatClaude, "message_stop")
}

func relayZTAPIWorkbench(c *gin.Context, path string, format types.RelayFormat, terminal string) {
	if c.Request.Method != http.MethodPost || c.Request.URL.Path != path || c.GetInt("id") < 1 || c.GetInt("token_id") < 1 ||
		len(c.Request.Header.Values("X-ZTAPI-Task")) != 1 || len(c.Request.Header.Values("X-ZTAPI-Hold")) != 1 {
		c.Status(http.StatusBadRequest)
		return
	}
	task, hold := c.GetHeader("X-ZTAPI-Task"), c.GetHeader("X-ZTAPI-Hold")
	if !workbenchReplayUUID.MatchString(task) || !workbenchReplayUUID.MatchString(hold) {
		c.Status(http.StatusBadRequest)
		return
	}
	if format == types.RelayFormatClaude {
		service.BindZTAPIWorkbenchMessagesHold(c, task, hold)
	} else {
		service.BindZTAPIWorkbenchRelayHold(c, task, hold)
	}
	if err := service.PreflightZTAPIWorkbenchRelay(c, format); err != nil {
		c.Status(err.StatusCode)
		return
	}
	outer := c.Writer
	buffer := &workbenchNativeResponse{ResponseWriter: outer, header: make(http.Header), status: http.StatusOK}
	optIn := c.Request.Header.Values(workbenchStreamHeader)
	c.Request.Header.Del(workbenchStreamHeader)
	if len(optIn) == 1 && optIn[0] == workbenchStreamProtocol {
		buffer.stream = newWorkbenchProvisionalStream(outer, c.Request.Context(), hold, terminal)
	}
	c.Writer = buffer
	c.Request = c.Request.WithContext(service.WithZTAPIWorkbenchUpstreamError(c.Request.Context()))
	defer func() { c.Writer = outer }()
	Relay(c, format)
	c.Writer = outer
	if status, metadata := service.ZTAPIWorkbenchUpstreamError(c.Request.Context()); status != 0 {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
		err := model.RecordZTAPIWorkbenchUpstreamError(ctx, task, hold, c.GetInt("id"), c.GetInt("token_id"), status, metadata)
		cancel()
		if err != nil {
			logger.LogError(c, "workbench upstream diagnostic write failed")
		}
	}
	settled := func() bool {
		var row model.ZTAPIRequestSettlement
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		return model.DB != nil && model.DB.WithContext(ctx).Where("operation_id = ? AND workbench_task_id = ? AND user_id = ? AND token_id = ?",
			hold, task, c.GetInt("id"), c.GetInt("token_id")).Take(&row).Error == nil &&
			row.Status == model.ZTAPISettlementSettled && row.Dispatched && row.FinalAttempt == 1
	}
	if buffer.stream != nil {
		verified := buffer.stream.finish(settled)
		if verified || outer.Written() || c.Request.Context().Err() != nil {
			return // HTTP already started. An unverified stream intentionally ends without a terminal event.
		}
	}
	c.Header("Cache-Control", "no-store")
	if buffer.header.Get("X-ZTAPI-Workbench-Error") == "pilot-limit" {
		c.Header("X-ZTAPI-Workbench-Error", "pilot-limit")
		c.Status(http.StatusTooManyRequests)
		return
	}
	if buffer.status >= 400 && !buffer.overflow {
		c.Status(buffer.status)
		return
	}
	if buffer.stream != nil || buffer.overflow || !strings.HasPrefix(buffer.header.Get("Content-Type"), "text/event-stream") ||
		!bytes.Contains(buffer.body.Bytes(), []byte("event: "+terminal+"\n")) || !settled() {
		c.Status(http.StatusBadGateway)
		return
	}
	c.Header("X-ZTAPI-Budget-Hold", hold)
	c.Data(http.StatusOK, "text/event-stream", buffer.body.Bytes())
}

type workbenchNativeResponse struct {
	gin.ResponseWriter
	header   http.Header
	body     bytes.Buffer
	status   int
	written  bool
	overflow bool
	stream   *workbenchProvisionalStream
}

func (w *workbenchNativeResponse) Header() http.Header { return w.header }
func (w *workbenchNativeResponse) Status() int         { return w.status }
func (w *workbenchNativeResponse) Written() bool       { return w.written }
func (w *workbenchNativeResponse) Size() int {
	if !w.written {
		return -1
	}
	if w.stream != nil {
		return w.stream.size() + w.body.Len()
	}
	return w.body.Len()
}
func (w *workbenchNativeResponse) WriteHeader(status int) {
	if !w.written && status > 0 {
		w.status = status
	}
}
func (w *workbenchNativeResponse) WriteHeaderNow() { w.written = true }
func (w *workbenchNativeResponse) Flush()          { w.WriteHeaderNow() }
func (w *workbenchNativeResponse) Write(p []byte) (int, error) {
	w.WriteHeaderNow()
	if w.stream != nil && w.status == http.StatusOK {
		if kind, _, err := mime.ParseMediaType(w.header.Get("Content-Type")); err == nil && kind == "text/event-stream" {
			if err := w.stream.consume(p); err != nil {
				return 0, err
			}
			return len(p), nil
		}
	}
	if w.overflow || len(p) > workbenchResponseLimit-w.body.Len() {
		w.overflow = true
		return 0, errors.New("workbench response exceeds buffer limit")
	}
	return w.body.Write(p)
}
func (w *workbenchNativeResponse) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
