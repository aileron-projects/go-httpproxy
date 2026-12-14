package main

import (
	"embed"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/aileron-projects/go-httpproxy"
	"golang.org/x/net/websocket"
)

// static contains only the client page so that
// the file server does not expose other files.
//
//go:embed index.html
var static embed.FS

func main() {
	// Run WebSocket server as backend.
	go func() {
		log.Println("WebSocket server is listening at: localhost:9090")
		if err := http.ListenAndServe(":9090", websocket.Handler(websocketHandler)); err != nil && err != http.ErrServerClosed {
			panic(err)
		}
		log.Println("WebSocket server closed")
	}()

	// Instantiate a proxy.
	proxy, err := httpproxy.NewProxy("http://localhost:9090")
	if err != nil {
		panic(err)
	}

	log.Println("proxy server is listening at: localhost:8080")
	mux := &http.ServeMux{}
	mux.Handle("/ws", proxy)
	mux.Handle("/", http.FileServerFS(static))
	if err := http.ListenAndServe(":8080", mux); err != nil && err != http.ErrServerClosed {
		panic(err)
	}
}

func websocketHandler(ws *websocket.Conn) {
	defer func() { _ = ws.Close() }() // Closing ws also stops the receiving goroutine.

	if err := websocket.Message.Send(ws, "Hello!! This is a WebSocket server!!"); err != nil {
		log.Println(err)
		return
	}

	// Receive messages from the client and echo them back.
	// Only this goroutine closes done.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			msg := ""
			if err := websocket.Message.Receive(ws, &msg); err != nil {
				log.Println(err)
				return
			}
			if err := websocket.Message.Send(ws, "Your message arrived: "+msg); err != nil {
				log.Println(err)
				return
			}
		}
	}()

	// Send the current time to the client every second.
	for {
		select {
		case <-ws.Request().Context().Done():
			return
		case <-done:
			return
		case <-time.After(time.Second):
		}
		if err := websocket.Message.Send(ws, fmt.Sprintf("It's %s\n", time.Now().Format(http.TimeFormat))); err != nil {
			log.Println(err)
			return
		}
	}
}
