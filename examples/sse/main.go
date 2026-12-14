package main

import (
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/aileron-projects/go-httpproxy"
)

func main() {
	// Run SSE server as backend.
	go func() {
		log.Println("SSE server is listening at: localhost:9090")
		if err := http.ListenAndServe(":9090", http.HandlerFunc(sseHandler)); err != nil && err != http.ErrServerClosed {
			panic(err)
		}
		log.Println("SSE server closed")
	}()

	// Instantiate a proxy.
	proxy, err := httpproxy.NewProxy("http://localhost:9090")
	if err != nil {
		panic(err)
	}

	log.Println("proxy server is listening at: localhost:8080")
	if err := http.ListenAndServe(":8080", proxy); err != nil && err != http.ErrServerClosed {
		panic(err)
	}
}

func sseHandler(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)

	// Set response headers.
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")

	// write writes a message and flushes it to the client immediately.
	write := func(format string, a ...any) error {
		if _, err := fmt.Fprintf(w, format, a...); err != nil {
			return err
		}
		return rc.Flush()
	}

	if err := write("Hello !!\n"); err != nil {
		log.Println(err)
		return
	}
	for range 30 {
		select {
		case <-r.Context().Done():
			log.Println("client closed connection")
			return
		case <-time.After(time.Second):
		}
		if err := write("It's %s\n", time.Now().Format(http.TimeFormat)); err != nil {
			log.Println(err)
			return
		}
	}
	if err := write("Goodbye !!\n"); err != nil {
		log.Println(err)
		return
	}
	log.Println("done!!")
}
