package handler

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestReadWSMessageBoundsDecompressedPayload(t *testing.T) {
	for _, size := range []int{1024, 16384} {
		result := make(chan error, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				result <- err
				return
			}
			defer conn.Close()
			conn.SetReadLimit(1024)
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			_, payload, err := readWSMessage(conn, 1024)
			if err == nil && len(payload) != size {
				err = errors.New("payload size changed")
			}
			result <- err
		}))
		dialer := websocket.Dialer{EnableCompression: true}
		conn, response, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		if response.Header.Get("Sec-WebSocket-Extensions") == "" {
			t.Fatal("compression was not negotiated")
		}
		if err := conn.WriteMessage(websocket.TextMessage, bytes.Repeat([]byte("x"), size)); err != nil {
			t.Fatal(err)
		}
		err = <-result
		if size == 1024 && err != nil {
			t.Fatalf("exact limit rejected: %v", err)
		}
		if size > 1024 && !errors.Is(err, websocket.ErrReadLimit) {
			t.Fatalf("decompressed limit error = %v", err)
		}
		conn.Close()
		server.Close()
	}
}
