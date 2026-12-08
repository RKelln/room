package relay

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestMaxPerRoom(t *testing.T) {
	r := New(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	r.MaxPerRoom = 2
	srv := httptest.NewServer(r)
	defer srv.Close()
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/" + strings.Repeat("a", 32)
	dial := func() *websocket.Conn {
		ws, _, err := websocket.Dial(ctx, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.CloseNow() })
		return ws
	}
	dial()
	dial()
	for r.count(strings.Repeat("a", 32)) < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	_, _, err := dial().Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusTryAgainLater {
		t.Fatalf("third connection: %v", err)
	}
}
