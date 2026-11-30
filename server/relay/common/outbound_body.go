package common

import (
	"io"

	"github.com/QuantumNous/new-api/common"
)

// Retain the storage identity internally while exposing only Read, not Close, to net/http.
type outboundStorageReader struct{ storage common.BodyStorage }

func (r outboundStorageReader) Read(p []byte) (int, error) { return r.storage.Read(p) }

// BorrowOutboundBodyStorage recognizes only bodies built below. The caller must not close the loan.
func BorrowOutboundBodyStorage(body io.Reader) (common.BodyStorage, bool) {
	view, ok := body.(outboundStorageReader)
	return view.storage, ok
}

// NewOutboundJSONBody wraps the already-marshaled upstream request body into a
// BodyStorage. When disk cache is enabled and the payload exceeds the configured
// threshold, the data is written to a temp file and the original []byte can be
// GC'd, significantly reducing the heap residency while waiting for the
// upstream provider to respond (the dominant cost for large base64 payloads).
//
// In memory mode the underlying memoryStorage reuses the same backing array,
// so this is equivalent to bytes.NewReader(data) in terms of memory usage.
//
// The caller MUST invoke closer.Close() once the upstream call has finished
// (typically via defer) to release the disk file / memory accounting.
//
// The returned reader hides Close to prevent the HTTP
// transport from prematurely closing the underlying BodyStorage. The returned
// size is meant to be propagated to http.Request.ContentLength because the
// type-erased io.Reader prevents net/http from auto-detecting it.
func NewOutboundJSONBody(data []byte) (body io.Reader, size int64, closer io.Closer, err error) {
	return NewOutboundBody(data)
}

// NewOutboundBody wraps an arbitrary already-built upstream body into the
// shared BodyStorage lifecycle used by JSON and multipart dispatches.
func NewOutboundBody(data []byte) (body io.Reader, size int64, closer io.Closer, err error) {
	storage, err := common.CreateBodyStorage(data)
	if err != nil {
		return nil, 0, nil, err
	}
	return outboundStorageReader{storage}, storage.Size(), storage, nil
}
