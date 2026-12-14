package httpproxy_test

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aileron-projects/go-httpproxy"
	"github.com/aileron-projects/go-tester"
)

type testTransport struct {
	req  *http.Request
	resp *http.Response
	err  error
}

func (t *testTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.req = req
	return t.resp, t.err
}

type checkClosedReadCloser struct {
	io.Reader
	closed bool
}

func (c *checkClosedReadCloser) Close() error {
	c.closed = true
	return nil
}

func TestProxy(t *testing.T) {
	t.Parallel()
	t.Run("simple request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://test.com", nil)
		tp := &testTransport{
			resp: &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Test": {"foo"}},
				Body:       io.NopCloser(strings.NewReader("resp body")),
			},
		}
		proxy := &httpproxy.Proxy{
			Transport: tp,
		}
		resp := httptest.NewRecorder()
		proxy.ServeHTTP(resp, req)
		tester.AssertEqual(t, http.MethodGet, tp.req.Method)
		tester.AssertEqual(t, "http://test.com", tp.req.URL.String())
		tester.AssertEqual(t, http.StatusBadRequest, resp.Result().StatusCode)
		tester.AssertEqual(t, "foo", resp.Header().Get("Test"))
		tester.AssertEqual(t, "resp body", resp.Body.String())
	})
	t.Run("request body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "http://test.com", strings.NewReader("req body"))
		tp := &testTransport{
			resp: &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{},
				Body:       http.NoBody,
			},
		}
		proxy := &httpproxy.Proxy{
			Transport: tp,
		}
		resp := httptest.NewRecorder()
		proxy.ServeHTTP(resp, req)
		tester.AssertEqual(t, http.MethodPost, tp.req.Method)
		b, _ := io.ReadAll(tp.req.Body)
		tester.AssertEqual(t, "req body", string(b))
	})
	t.Run("pre roundtrip", func(t *testing.T) {
		bodyBefore := &checkClosedReadCloser{Reader: strings.NewReader("req body")}
		bodyAfter := &checkClosedReadCloser{Reader: strings.NewReader("replaced body")}
		req := httptest.NewRequest(http.MethodPost, "http://test.com", bodyBefore)
		req.Header.Set("Test", "foo")
		tp := &testTransport{
			resp: &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{},
				Body:       http.NoBody,
			},
		}
		proxy := &httpproxy.Proxy{
			PreRoundTrip: func(pr *httpproxy.ProxyRequest) error {
				pr.Out.Header.Set("Test", "bar")
				pr.Out.Body = bodyAfter
				return nil
			},
			Transport: tp,
		}
		resp := httptest.NewRecorder()
		proxy.ServeHTTP(resp, req)
		tester.AssertEqual(t, "bar", tp.req.Header.Get("Test"))
		b, _ := io.ReadAll(tp.req.Body)
		tester.AssertEqual(t, "replaced body", string(b))
		tester.AssertEqual(t, true, bodyBefore.closed)
		tester.AssertEqual(t, true, bodyAfter.closed)
	})
	t.Run("post roundtrip", func(t *testing.T) {
		bodyBefore := &checkClosedReadCloser{Reader: strings.NewReader("resp body")}
		bodyAfter := &checkClosedReadCloser{Reader: strings.NewReader("replaced body")}
		req := httptest.NewRequest(http.MethodPost, "http://test.com", strings.NewReader("req body"))
		tp := &testTransport{
			resp: &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Test": []string{"foo"}},
				Body:       bodyBefore,
			},
		}
		proxy := &httpproxy.Proxy{
			PostRoundTrip: func(in *httpproxy.In, out *httpproxy.Out) error {
				out.Res.Header.Set("Test", "bar")
				out.Res.Body = bodyAfter
				return nil
			},
			Transport: tp,
		}
		resp := httptest.NewRecorder()
		proxy.ServeHTTP(resp, req)
		tester.AssertEqual(t, "bar", resp.Result().Header.Get("Test"))
		b, _ := io.ReadAll(resp.Result().Body)
		tester.AssertEqual(t, "replaced body", string(b))
		tester.AssertEqual(t, true, bodyBefore.closed)
		tester.AssertEqual(t, true, bodyAfter.closed)
	})
	t.Run("pre roundtrip error", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://test.com", nil)
		tp := &testTransport{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{},
				Body:       http.NoBody,
			},
		}
		var got *httpproxy.Error
		proxy := &httpproxy.Proxy{
			Transport: tp,
			PreRoundTrip: func(pr *httpproxy.ProxyRequest) error {
				return io.ErrUnexpectedEOF
			},
			ErrorHandler: func(_ http.ResponseWriter, _ *http.Request, err *httpproxy.Error) {
				got = err
			},
		}
		resp := httptest.NewRecorder()
		proxy.ServeHTTP(resp, req)
		tester.AssertEqual(t, io.ErrUnexpectedEOF, got.Inner)
		tester.AssertEqual(t, httpproxy.ErrPreRoundTrip, got.Cause)
	})
	t.Run("post roundtrip error", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://test.com", nil)
		tp := &testTransport{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{},
				Body:       http.NoBody,
			},
		}
		var got *httpproxy.Error
		proxy := &httpproxy.Proxy{
			Transport: tp,
			PostRoundTrip: func(i *httpproxy.In, o *httpproxy.Out) error {
				return io.ErrUnexpectedEOF

			},
			ErrorHandler: func(_ http.ResponseWriter, _ *http.Request, err *httpproxy.Error) {
				got = err
			},
		}
		resp := httptest.NewRecorder()
		proxy.ServeHTTP(resp, req)
		tester.AssertEqual(t, io.ErrUnexpectedEOF, got.Inner)
		tester.AssertEqual(t, httpproxy.ErrPostRoundTrip, got.Cause)
	})
	t.Run("upgrade error", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://test.com", nil)
		req.Header.Set("Connection", "upgrade")
		req.Header.Set("Upgrade", "test-protocol")
		tp := &testTransport{
			resp: &http.Response{
				StatusCode: http.StatusSwitchingProtocols,
				Header:     http.Header{"Connection": []string{"upgrade"}, "Upgrade": []string{"test-protocol"}},
				Body:       http.NoBody, // Cause an error.
			},
		}
		var got *httpproxy.Error
		proxy := &httpproxy.Proxy{
			Transport: tp,
			ErrorHandler: func(_ http.ResponseWriter, _ *http.Request, err *httpproxy.Error) {
				got = err
			},
		}
		resp := httptest.NewRecorder()
		proxy.ServeHTTP(resp, req)
		tester.AssertEqual(t, httpproxy.ErrNonSwitchable, got.Cause)
		tester.AssertEqual(t, true, got.Writable())
	})
	t.Run("send response error", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://test.com", nil)
		tp := &testTransport{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Test": []string{"foo"}},
				Body:       io.NopCloser(tester.NewMaxReader(strings.NewReader("resp body"), 4, tester.ErrMaxRead)),
			},
		}
		var got *httpproxy.Error
		proxy := &httpproxy.Proxy{
			Transport: tp,
			ErrorHandler: func(_ http.ResponseWriter, _ *http.Request, err *httpproxy.Error) {
				got = err
			},
		}
		resp := httptest.NewRecorder()
		func() {
			// ResponseRecorder is not a Hijacker, so the proxy panics to abort the response.
			defer func() {
				tester.AssertEqual(t, any(http.ErrAbortHandler), recover())
			}()
			proxy.ServeHTTP(resp, req)
		}()
		tester.AssertEqual(t, http.StatusOK, resp.Result().StatusCode)
		tester.AssertEqual(t, "foo", resp.Header().Get("Test"))
		tester.AssertEqual(t, "resp", resp.Body.String())
		tester.AssertEqual(t, httpproxy.ErrReadResponse, got.Cause)
		tester.AssertEqual(t, false, got.Writable())
	})
}

// TestProxyIncompleteResponse checks that the client can detect
// a response whose body was cut off by the backend.
func TestProxyIncompleteResponse(t *testing.T) {
	t.Parallel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("partial-"))
		_ = http.NewResponseController(w).Flush()
		if r.URL.Path == "/complete" {
			_, _ = w.Write([]byte("complete"))
			return
		}
		panic(http.ErrAbortHandler) // Cut off the chunked response.
	}))
	t.Cleanup(backend.Close) // Subtests run in parallel after this function returns.

	newProxy := func(t *testing.T, errs chan<- *httpproxy.Error) *httpproxy.Proxy {
		t.Helper()
		proxy, err := httpproxy.NewProxy(backend.URL)
		tester.AssertEqual(t, nil, err)
		proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err *httpproxy.Error) {
			if w != nil {
				t.Errorf("unexpected writable error: %v", err)
			}
			errs <- err
		}
		return proxy
	}

	testCases := map[string]struct {
		http2 bool
	}{
		"HTTP/1.1": {http2: false},
		"HTTP/2":   {http2: true},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			errs := make(chan *httpproxy.Error, 1)
			front := httptest.NewUnstartedServer(newProxy(t, errs))
			front.EnableHTTP2 = tc.http2
			front.StartTLS()
			defer front.Close()
			client := front.Client()

			// Incomplete response must result in an error on the client side.
			res, err := client.Get(front.URL + "/incomplete")
			tester.AssertEqual(t, nil, err)
			tester.AssertEqual(t, http.StatusOK, res.StatusCode)
			tester.AssertEqual(t, tc.http2, res.ProtoMajor == 2)
			b, err := io.ReadAll(res.Body)
			_ = res.Body.Close()
			tester.AssertEqual(t, "partial-", string(b))
			if err == nil {
				t.Fatal("expected an error when reading the incomplete body, got nil")
			}
			got := <-errs
			tester.AssertEqual(t, httpproxy.ErrReadResponse, got.Cause)
			tester.AssertEqual(t, false, got.Writable())

			// Complete response must not be affected.
			res, err = client.Get(front.URL + "/complete")
			tester.AssertEqual(t, nil, err)
			b, err = io.ReadAll(res.Body)
			_ = res.Body.Close()
			tester.AssertEqual(t, nil, err)
			tester.AssertEqual(t, "partial-complete", string(b))
			select {
			case got := <-errs:
				t.Fatalf("unexpected error: %v", got)
			default:
			}
		})
	}
}

// TestProxyUpgradeBackendClose checks that the client receives EOF
// when the backend closes an upgraded connection.
func TestProxyUpgradeBackendClose(t *testing.T) {
	t.Parallel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, _ := http.NewResponseController(w).Hijack()
		_, _ = conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: test\r\n\r\nbye"))
		_ = conn.Close()
	}))
	defer backend.Close()
	proxy, _ := httpproxy.NewProxy(backend.URL)
	front := httptest.NewServer(proxy)
	defer front.Close()

	conn, err := net.Dial("tcp", front.Listener.Addr().String())
	tester.AssertEqual(t, nil, err)
	defer func() { _ = conn.Close() }()
	_, _ = conn.Write([]byte("GET / HTTP/1.1\r\nHost: test\r\nConnection: Upgrade\r\nUpgrade: test\r\n\r\n"))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	b, err := io.ReadAll(conn) // Must reach EOF before the deadline.
	tester.AssertEqual(t, nil, err)
	tester.AssertEqual(t, true, strings.HasSuffix(string(b), "bye"))
}
