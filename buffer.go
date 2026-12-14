package httpproxy

import (
	"io"
	"mime"
	"net/http"
	"slices"
	"sync"
)

// StreamTypes is the list of media types
// that should be proxied as stream.
var StreamTypes = []string{
	"text/event-stream",
	"application/grpc",
	"application/grpc+proto",
	"application/grpc-web+proto",
	"multipart/x-mixed-replace",
	"application/x-ndjson",
	"application/jsonlines",
	"application/x-jsonlines",
}

// pool is the buffer pool.
var pool = sync.Pool{
	New: func() any {
		buf := make([]byte, 1<<14) // 16 KiB
		return &buf
	},
}

// copyBuf copies from src to dst using a pooled buffer.
// It returns nil when src reached EOF.
func copyBuf(dst io.Writer, src io.Reader) error {
	buf := *pool.Get().(*[]byte)
	defer pool.Put(&buf)
	_, err := io.CopyBuffer(dst, src, buf)
	return err
}

// copyResponseBody copies proxy response body.
// w should be the frontend response writer and res
// should be the response to the proxy request.
// It returns readErr when reading the response body from the backend failed
// and writeErr when writing it to the frontend failed.
// At most one of them is non-nil.
func copyResponseBody(w http.ResponseWriter, res *http.Response) (readErr, writeErr error) {
	var dst io.Writer = w
	switch {
	case res.ContentLength < 0:
		dst = withImmediateFlushWriter(w) // Any streaming type response.
	case slices.Contains(res.TransferEncoding, "chunked"):
		// Chunked response.
		// net/http moves the Transfer-Encoding header to res.TransferEncoding
		// and sets ContentLength to -1 for chunked responses,
		// so they are usually handled by the case above.
		// This case makes the handling of chunked responses explicit.
		dst = withImmediateFlushWriter(w)
	default:
		mt, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
		if slices.Contains(StreamTypes, mt) {
			dst = withImmediateFlushWriter(w) // Stream content types.
		}
	}
	src := &errRecordReader{inner: res.Body}
	buf := *pool.Get().(*[]byte)
	defer pool.Put(&buf)
	_, err := io.CopyBuffer(dst, src, buf)
	if src.err != nil {
		return src.err, nil
	}
	return nil, err
}

// errRecordReader records the first non-EOF error returned from the inner reader.
// It is used for distinguishing read errors from write errors in [io.Copy].
type errRecordReader struct {
	inner io.Reader
	err   error
}

func (r *errRecordReader) Read(p []byte) (int, error) {
	n, err := r.inner.Read(p)
	if err != nil && err != io.EOF && r.err == nil {
		r.err = err
	}
	return n, err
}

// withImmediateFlushWriter wraps the [net/http.ResponseWriter] with
// immediateFlushWriter if the rw implements `FlushError() error` or `Flush()`.
// Otherwise, it returns rw.
func withImmediateFlushWriter(rw http.ResponseWriter) io.Writer {
	fw := rw
	for {
		if flusher, ok := fw.(interface{ FlushError() error }); ok {
			return &immediateFlushWriter{
				inner: rw, // Use rw, not fw.
				flush: flusher.FlushError,
			}
		}
		if flusher, ok := fw.(interface{ Flush() error }); ok {
			return &immediateFlushWriter{
				inner: rw, // Use rw, not fw.
				flush: flusher.Flush,
			}
		}
		if flusher, ok := fw.(http.Flusher); ok {
			return &immediateFlushWriter{
				inner: rw, // Use rw, not fw.
				flush: func() error {
					flusher.Flush()
					return nil
				},
			}
		}
		if uw, ok := fw.(interface{ Unwrap() http.ResponseWriter }); ok {
			fw = uw.Unwrap()
			continue
		}
		return rw
	}
}

// immediateFlushWriter flushes immediately after each Write call.
// The inner writer and flusher must not be nil.
type immediateFlushWriter struct {
	inner io.Writer
	flush func() error
}

func (f *immediateFlushWriter) Write(p []byte) (n int, err error) {
	defer func() {
		e := f.flush()
		if err == nil {
			err = e
		}
	}()
	return f.inner.Write(p)
}
