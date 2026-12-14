package httpproxy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// ProxyRequest represents the frontend and backend requests.
type ProxyRequest struct {
	// In is the request received by the proxy.
	// In other words, it is the request from frontend.
	// In must not be modified.
	In *http.Request
	// Out is the request which will be sent by the proxy.
	// In other words, it is the request to backend.
	// The PreRoundTrip function may modify or replace this request,
	// but must not set it to nil.
	// Hop-by-hop headers are removed from this request
	// before PreRoundTrip is called.
	Out *http.Request
}

// In represents the frontend request and response.
type In struct {
	// Req is the frontend-side request.
	// Req must not be modified.
	Req *http.Request
	// Res is the frontend-side response.
	// Res must not be modified.
	Res http.ResponseWriter
}

// Out represents the backend request and response.
type Out struct {
	// Req is the backend-side request.
	// Req must not be modified.
	Req *http.Request
	// Res is the backend-side response.
	// Res can be modified or replaced, but must not be set to nil.
	Res *http.Response
}

// Proxy is an HTTP proxy.
// It implements [net/http.Handler].
type Proxy struct {
	// The transport used to perform proxy requests.
	// If nil, [net/http.DefaultTransport] is used.
	Transport http.RoundTripper
	// PreRoundTrip is called just before the round trip.
	// The In request must not be modified in the function.
	// The Out request can be modified in the function.
	// PreRoundTrip can be used for rewriting the request URL,
	// changing the request context, and so on.
	// If PreRoundTrip returns a non-nil error, the proxy stops
	// processing the request and calls ErrorHandler.
	PreRoundTrip func(*ProxyRequest) error
	// PostRoundTrip is called just after the round trip.
	// The given response is the response from backend.
	// In and Out requests must not be modified in PostRoundTrip.
	// In holds the frontend-side request and response.
	// Out holds the backend-side request and response.
	PostRoundTrip func(*In, *Out) error
	// ErrorHandler is the optional error handler.
	// If non-nil, it is called with any error that occurs while proxying.
	// If nil, a default error handler is used.
	// The ResponseWriter is nil when the response is not writable.
	//
	// If an error occurs after the response to the client has been started,
	// the proxy aborts the response after calling ErrorHandler so that
	// the client does not treat the incomplete response as complete.
	// For HTTP/1.x, the proxy hijacks and closes the connection.
	// For HTTP/2, or when the connection cannot be hijacked,
	// the proxy panics with [net/http.ErrAbortHandler].
	// Middleware that recovers panics should re-panic [net/http.ErrAbortHandler].
	ErrorHandler func(http.ResponseWriter, *http.Request, *Error)

	// TODO: Support more fine-grained connection management.
	// For example, https://github.com/golang/go/issues/75830
}

func (p *Proxy) handleError(w http.ResponseWriter, r *http.Request, err *Error) {
	// If the request was canceled, change the error cause to [ErrClientCanceled]
	// and mark the error as non-writable.
	if cause := context.Cause(r.Context()); errors.Is(cause, context.Canceled) {
		err.Cause = ErrClientCanceled
		err.written = true
	}
	if !err.Writable() {
		w = nil // Response is not writable.
	}
	if eh := p.ErrorHandler; eh != nil {
		eh(w, r, err)
		return
	}
	if w != nil {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(http.StatusText(http.StatusBadGateway)))
	}
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	outReq := newProxyRequest(r)
	if body := outReq.Body; body != nil {
		defer func() { _ = body.Close() }()
	}

	// Pre-round-trip hook.
	if preRT := p.PreRoundTrip; preRT != nil {
		bodyBefore := outReq.Body
		pr := &ProxyRequest{In: r, Out: outReq}
		if err := preRT(pr); err != nil {
			p.handleError(w, r, &Error{Inner: err, Cause: ErrPreRoundTrip})
			return
		}
		outReq = pr.Out // Request may be changed.
		bodyAfter := outReq.Body
		if bodyAfter != nil && bodyAfter != bodyBefore { // Check if the request body was replaced.
			defer func() { _ = bodyAfter.Close() }() // Close replaced request body.
		}
	}

	outCtx, cancel := context.WithCancel(outReq.Context())
	defer cancel()
	outReq = outReq.WithContext(outCtx)

	transport := cmp.Or(p.Transport, http.DefaultTransport)
	outRes, err := transport.RoundTrip(outReq)
	if err != nil {
		p.handleError(w, r, &Error{Inner: err, Cause: ErrRoundTrip})
		return
	}
	resBody := outRes.Body // Capture now. outRes.Body may be changed later.
	defer func() { _ = resBody.Close() }()

	// Post-round-trip hook.
	if postRT := p.PostRoundTrip; postRT != nil {
		in := &In{Req: r, Res: w}
		out := &Out{Req: outReq, Res: outRes}
		bodyBefore := outRes.Body
		if err := postRT(in, out); err != nil {
			p.handleError(w, r, &Error{Inner: err, Cause: ErrPostRoundTrip})
			return
		}
		outRes = out.Res // Response may be changed.
		bodyAfter := outRes.Body
		if bodyAfter != nil && bodyAfter != bodyBefore { // Check if the response body was replaced.
			defer func() { _ = bodyAfter.Close() }() // Close replaced response body.
		}
	}

	// Deal with 101 Switching Protocols responses (WebSocket, h2c, etc.).
	if outRes.StatusCode == http.StatusSwitchingProtocols {
		if err := handleUpgradeResponse(w, outReq, outRes); err != nil {
			p.handleError(w, r, err)
		}
		return
	}

	if err := sendResponse(w, outRes); err != nil {
		p.handleError(w, r, err)
		if !err.Writable() {
			// The response was sent partially.
			// Abort it so that the client does not treat it as complete.
			abortResponse(w, r)
		}
	}
}

// abortResponse aborts the response that has already been started
// so that the client can detect that the response is incomplete.
// For HTTP/1.x, it closes the connection using [http.Hijacker]
// so that the terminating chunk is not sent.
// For HTTP/2 and later, or if the connection cannot be hijacked,
// it panics with [http.ErrAbortHandler], which makes the server
// reset the stream (or close the connection) without logging the panic.
func abortResponse(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor == 1 {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_ = conn.Close()
			return
		}
	}
	panic(http.ErrAbortHandler)
}

// newProxyRequest returns a new request to be sent by the proxy to the backend.
func newProxyRequest(in *http.Request) *http.Request {
	out := in.Clone(in.Context())
	out.Host = ""
	// The client's "Connection: close" is hop-by-hop.
	// Do not propagate it to the backend so that the backend connection can be reused.
	out.Close = false
	if in.ContentLength == 0 {
		out.Body = nil // Issue 16036: nil Body for http.Transport retries
	}
	if out.Header == nil {
		out.Header = make(http.Header, 0)
	}
	if _, ok := out.Header["User-Agent"]; !ok {
		out.Header.Set("User-Agent", "") // Don't send the default Go User-Agent.
	}
	removeHopByHopHeaders(out.Header)
	if httpguts.HeaderValuesContainsToken(in.Header["Te"], "trailers") {
		out.Header.Set("Te", "trailers")
	}
	if httpguts.HeaderValuesContainsToken(in.Header["Connection"], "upgrade") {
		out.Header.Set("Connection", "upgrade")
		out.Header.Set("Upgrade", in.Header.Get("Upgrade"))
	}
	return out
}

// sendResponse sends the backend response to the frontend.
// in is the frontend response writer.
// out is the backend response.
func sendResponse(in http.ResponseWriter, out *http.Response) *Error {
	outHeader := out.Header.Clone() // Do not modify out.Header directly.
	removeHopByHopHeaders(outHeader)
	copyHeaders(in.Header(), outHeader)
	if n := len(out.Trailer); n > 0 {
		announcedTrailerKeys := make([]string, 0, n)
		for k := range out.Trailer {
			announcedTrailerKeys = append(announcedTrailerKeys, k)
		}
		in.Header().Add("Trailer", strings.Join(announcedTrailerKeys, ", "))
	}
	in.WriteHeader(out.StatusCode)
	readErr, writeErr := copyResponseBody(in, out)
	if readErr != nil {
		return &Error{Inner: readErr, Cause: ErrReadResponse, written: true}
	}
	if writeErr != nil {
		return &Error{Inner: writeErr, Cause: ErrWriteResponse, written: true}
	}

	_ = out.Body.Close() // Close before populating trailers.

	if len(out.Trailer) > 0 {
		// Force chunking if we saw a response trailer.
		if err := http.NewResponseController(in).Flush(); err != nil {
			return &Error{Inner: err, Cause: ErrFlushResponse, written: true}
		}
		copyTrailers(in.Header(), out.Trailer)
	}
	return nil
}

// handleUpgradeResponse handles protocol upgrade.
// This function is called when [net/http.StatusSwitchingProtocols] is detected.
// See also handleUpgradeResponse function in
// https://go.dev/src/net/http/httputil/reverseproxy.go
func handleUpgradeResponse(inRes http.ResponseWriter, outReq *http.Request, outRes *http.Response) *Error {
	requestedType := upgradeType(outReq.Header)
	respondedType := upgradeType(outRes.Header)
	if !strings.EqualFold(requestedType, respondedType) {
		return &Error{
			Cause:  ErrProtocolMismatch,
			Detail: fmt.Sprintf("backend tried to switch protocol %q when %q was requested", respondedType, requestedType),
		}
	}

	backConn, ok := outRes.Body.(io.ReadWriteCloser)
	if !ok {
		return &Error{
			Cause:  ErrNonSwitchable,
			Detail: "101 switching protocols response with non-writable body (" + fmt.Sprintf("%T", outRes.Body) + ")",
		}
	}
	defer func() { _ = backConn.Close() }() // Ensure close.

	// Ensure that the cancellation of a request closes the backend.
	// See issue https://golang.org/issue/35559.
	backConnCloseCh := make(chan bool)
	defer close(backConnCloseCh)
	go func() {
		select {
		case <-outReq.Context().Done():
		case <-backConnCloseCh:
		}
		_ = backConn.Close()
	}()

	frontConn, brw, err := http.NewResponseController(inRes).Hijack()
	if err != nil {
		return &Error{
			Inner:  err,
			Cause:  ErrNonSwitchable,
			Detail: "can't switch protocols using non-Hijacker ResponseWriter (" + fmt.Sprintf("%T", inRes) + ")",
		}
	}
	defer func() { _ = frontConn.Close() }() // Ensure close.

	copyHeaders(inRes.Header(), outRes.Header)

	resp := *outRes              // Shallow copy so that outRes is not modified.
	resp.Header = inRes.Header() // Headers to be responded.
	resp.Body = nil              // Avoid writing body. We copy using frontConn and backConn.
	if err := resp.Write(brw); err != nil {
		return &Error{Inner: err, Cause: ErrWriteResponse, written: true}
	}
	if err := brw.Flush(); err != nil {
		return &Error{Inner: err, Cause: ErrFlushResponse, written: true}
	}

	// Copy data in both directions.
	// When one direction reaches EOF, the EOF is propagated to the peer
	// by half-closing the connection so that the other direction can still finish.
	// When one direction fails, or the connection cannot be half-closed,
	// return immediately so that both connections are closed by the deferred calls.
	// The buffer size 2 lets the remaining goroutine exit without being blocked.
	errChan := make(chan error, 2)
	go func() { errChan <- copyAndCloseWrite(frontConn, backConn) }()
	go func() { errChan <- copyAndCloseWrite(backConn, frontConn) }()
	err = <-errChan
	if err == nil {
		err = <-errChan // Half-closed. Wait for the other direction to finish.
	}
	if err != nil && err != errNoHalfClose {
		return &Error{Inner: err, Cause: ErrBidirectionalCom, written: true}
	}
	return nil
}

// errNoHalfClose is returned from [copyAndCloseWrite] when
// the copy finished successfully but dst could not be half-closed.
var errNoHalfClose = errors.New("connection cannot be half-closed")

// copyAndCloseWrite copies from src to dst until src reaches EOF
// and then half-closes dst to propagate the EOF to the peer.
// It returns errNoHalfClose if dst does not support CloseWrite
// or CloseWrite failed.
//
// dst is expected to be one of the following types, all of which implement CloseWrite.
//   - Frontend: the connection hijacked from [net/http.ResponseWriter],
//     which is [*net.TCPConn] for plain HTTP or [*crypto/tls.Conn] for HTTPS.
//   - Backend: the body of the 101 Switching Protocols response returned from
//     [net/http.Transport], which is an unexported type in net/http.
//     Its CloseWrite calls CloseWrite of the underlying [*net.TCPConn] or
//     [*crypto/tls.Conn], or returns an error wrapping [net/http.ErrNotSupported]
//     if it is not available.
//
// Note that CloseWrite of [*crypto/tls.Conn] sends a close_notify alert
// but does not half-close the underlying TCP connection.
// Other types, for example connections from a custom [net/http.RoundTripper]
// or dialer, may not implement CloseWrite. In that case, errNoHalfClose is returned
// and the caller closes both connections instead of half-closing.
func copyAndCloseWrite(dst io.Writer, src io.Reader) error {
	if err := copyBuf(dst, src); err != nil {
		return err
	}
	cw, ok := dst.(interface{ CloseWrite() error })
	if !ok || cw.CloseWrite() != nil {
		return errNoHalfClose
	}
	return nil
}
