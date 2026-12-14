# WebSocket proxy example

## About

This directory provides an example of proxying WebSocket connections.

- [index.html](./index.html): WebSocket client for testing
- [main.go](./main.go): runs the proxy server and a mock WebSocket server

## Run

```sh
go run .
```

The client page is embedded into the binary, so it can also be run from the repository root
with `go run ./examples/websocket/`.

This runs the following servers.

- `localhost:9090/`: mock WebSocket server
- `localhost:8080/ws`: proxy server that proxies WebSocket connections to `localhost:9090`
- `localhost:8080/`: file server that serves the client page ([index.html](./index.html))

## Test

- Open the client page at `localhost:8080`
- Enter a message and submit it
- The server then replies to your message
