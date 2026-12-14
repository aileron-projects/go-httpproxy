<!-- markdownlint-disable MD013 MD033 MD041 -->

<div align="center">

[![Release](https://img.shields.io/github/v/release/aileron-projects/go-httpproxy?sort=semver)](https://github.com/aileron-projects/go-httpproxy/releases)
[![Reference](https://pkg.go.dev/badge/github.com/aileron-projects/go-httpproxy.svg)](https://pkg.go.dev/github.com/aileron-projects/go-httpproxy)
[![Test](https://github.com/aileron-projects/go-httpproxy/actions/workflows/test.yaml/badge.svg)](https://github.com/aileron-projects/go-httpproxy/actions/workflows/test.yaml)
[![Wiki](https://img.shields.io/badge/-DeepWiki-grey?logo=github)](https://deepwiki.com/aileron-projects/go-httpproxy)
[![Insights](https://img.shields.io/badge/-OSS%20Insights-grey?logo=github)](https://deps.dev/go/github.com%2Faileron-projects%2Fgo-httpproxy)

</div>

# go-httpproxy

**Flexible and powerful HTTP proxy library for Go.**

## Features

- Reverse proxy as a plain `http.Handler`
- Hooks before and after the round trip to rewrite requests and responses
- Custom error handler. Errors are passed to it, and HTTP/1.x responses that fail midway
  are aborted by closing the connection instead of panicking
  (unlike `net/http/httputil.ReverseProxy`, which panics with `http.ErrAbortHandler`)
- Streaming of requests and responses, including **SSE**, gRPC, NDJSON and chunked responses
- Protocol upgrades (`101 Switching Protocols`) such as **WebSocket**
- Helpers for `Forwarded`, `X-Forwarded-*` and `Via` headers

## Installation

```sh
go get github.com/aileron-projects/go-httpproxy
```

Requires Go 1.26 or later (see [go.mod](./go.mod)).

## Quick start

`NewProxy` returns a proxy that balances requests over the given targets by round-robin.

```go
proxy, err := httpproxy.NewProxy("http://localhost:8081/", "http://localhost:8082/")
if err != nil {
    log.Fatal(err)
}

log.Println("proxy server is listening at: localhost:8080")
if err := http.ListenAndServe(":8080", proxy); err != nil {
    log.Fatal(err)
}
```

The proxy also sets `Via`, `Forwarded` and `X-Forwarded-*` headers on the backend request.

## Usage

### The `Proxy` struct

`Proxy` implements `http.Handler`. All fields are optional.

| Field | Description |
| :--- | :--- |
| `Transport` | `http.RoundTripper` for backend requests. Defaults to `http.DefaultTransport`. |
| `PreRoundTrip` | Called before the round trip. Modify `ProxyRequest.Out` here (URL, headers, context, ...). |
| `PostRoundTrip` | Called after the round trip. Modify the backend response `Out.Res` here. |
| `ErrorHandler` | Handles errors while proxying. Defaults to responding `502 Bad Gateway`. |

Returning a non-nil error from a hook stops proxying and calls `ErrorHandler`.
See [GoDoc](https://pkg.go.dev/github.com/aileron-projects/go-httpproxy#Proxy) for details.

### Rewrite the request

Use `PreRoundTrip` to choose the backend and set forwarding headers.
`RewriteURL` replaces the scheme and host, and joins the path and query with the template URL.

```go
target, _ := url.Parse("http://localhost:9999/api")

proxy := &httpproxy.Proxy{
    PreRoundTrip: func(pr *httpproxy.ProxyRequest) error {
        // pr.In is the client request (read only). pr.Out is the backend request.
        httpproxy.RewriteURL(pr.Out.URL, target) // /foo -> http://localhost:9999/api/foo
        httpproxy.SetForwardedHeader(pr.In, pr.Out.Header)
        httpproxy.SetXForwardedHeaders(pr.In, pr.Out.Header)
        return nil
    },
}
```

`RewriteURL` does not normalize the path, in the same way as `net/http/httputil.ReverseProxy`.
For example, `/../secret` is sent to the backend as `/api/../secret`.

`SetForwardedHeader`, `SetXForwardedHeaders` and `SetViaHeader` append their values to
the headers sent by the client, as the RFCs require for proxies behind other proxies.
Only the last value, which is set by this proxy, is trustworthy.
When the proxy is the edge and receives requests directly from clients,
delete the client's headers before setting them.

```go
pr.Out.Header.Del("Forwarded")
pr.Out.Header.Del("X-Forwarded-For")
httpproxy.SetForwardedHeader(pr.In, pr.Out.Header)
httpproxy.SetXForwardedHeaders(pr.In, pr.Out.Header)
```

### Modify the response

Use `PostRoundTrip` to inspect or modify the backend response before it is sent to the client.

```go
proxy.PostRoundTrip = func(in *httpproxy.In, out *httpproxy.Out) error {
    out.Res.Header.Del("Server")
    return nil
}
```

### Custom error handler

`Error.Cause` tells where the error occurred (e.g. `ErrPreRoundTrip`, `ErrRoundTrip`, `ErrReadResponse`, `ErrClientCanceled`).
When the response has already been written, `w` is nil and `Writable()` returns false.

If the response fails midway (for example, the backend closes the connection while sending the body),
the proxy aborts the response after calling `ErrorHandler` so that the client does not treat it as complete.
For HTTP/1.x, the proxy closes the connection.
For HTTP/2, it panics with `http.ErrAbortHandler`, which resets the stream.
Middleware that recovers panics should re-panic `http.ErrAbortHandler`.

```go
proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err *httpproxy.Error) {
    log.Println("ERROR:", err)
    if w == nil || !err.Writable() {
        return // Response already started. Cannot write an error response.
    }
    status := http.StatusBadGateway
    if errors.Is(err.Cause, httpproxy.ErrPreRoundTrip) || errors.Is(err.Cause, httpproxy.ErrPostRoundTrip) {
        status = http.StatusInternalServerError
    }
    http.Error(w, http.StatusText(status), status)
}
```

### Streaming

Responses are flushed to the client on every write when the content length is unknown,
the response is chunked, or the media type is listed in `httpproxy.StreamTypes`
(e.g. `text/event-stream`, `application/grpc`).
Append to `StreamTypes` at initialization to treat other media types as streams.

## Docs & Examples

- [GoDoc](https://pkg.go.dev/github.com/aileron-projects/go-httpproxy)
- [examples/rest/](./examples/rest/): proxy REST APIs
- [examples/sse/](./examples/sse/): proxy Server-Sent Events
- [examples/websocket/](./examples/websocket/): proxy WebSocket
- [examples/external-service/](./examples/external-service/): proxy to external APIs
- [examples/error-handler/](./examples/error-handler/): custom error handling

Run an example with `go run ./examples/<name>/`, then access `localhost:8080`.

## References

- [net/http/httputil](https://pkg.go.dev/net/http/httputil)

## License

[Apache License 2.0](./LICENSE)
