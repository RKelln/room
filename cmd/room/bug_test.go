package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RKelln/room/internal/relay"
)

func TestBugURL(t *testing.T) {
	id := strings.Repeat("a", 32)
	for in, want := range map[string]string{
		"wss://relay.example.org":       "https://relay.example.org/v1/" + id + "/bug",
		"wss://relay.example.org/":      "https://relay.example.org/v1/" + id + "/bug",
		"ws://192.168.1.5:8765":         "http://192.168.1.5:8765/v1/" + id + "/bug",
		"wss://example.org/room-relay/": "https://example.org/room-relay/v1/" + id + "/bug",
	} {
		if got, err := bugURL(in, id); err != nil || got != want {
			t.Fatalf("%s: %q %v", in, got, err)
		}
	}
	if _, err := bugURL("https://x", id); err == nil {
		t.Fatal("https relay address accepted")
	}
}

func TestSendBug(t *testing.T) {
	id := strings.Repeat("a", 32)
	r := relay.New(slog.New(slog.NewTextHandler(io.Discard, nil)), []string{id})
	srv := httptest.NewServer(r)
	defer srv.Close()
	ws := "ws" + strings.TrimPrefix(srv.URL, "http")

	_, err := sendBug(ws, id, relay.Bug{Text: "x"})
	if err == nil || !strings.Contains(err.Error(), "does not take reports") {
		t.Fatalf("relay with reports off: %v", err)
	}
	path := filepath.Join(t.TempDir(), "bugs.jsonl")
	if err := r.EnableBugs(path); err != nil {
		t.Fatal(err)
	}
	n, err := sendBug(ws, id, relay.Bug{Text: "status says not connected", Name: "Ben", Doctor: strings.Repeat("log line \"q\"\n", 1000)})
	if err != nil || len(n) != 6 {
		t.Fatalf("send: %q %v", n, err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), n) {
		t.Fatalf("not stored: %s", b)
	}
	if _, err := sendBug(ws, strings.Repeat("b", 32), relay.Bug{Text: "x"}); err == nil || !strings.Contains(err.Error(), "unknown room") {
		t.Fatalf("other room: %v", err)
	}
}

func TestFitDoctor(t *testing.T) {
	b := relay.Bug{Text: "x", Doctor: strings.Repeat(`{"msg":"é \"quoted\""}`+"\n", 8000) + "THE END"}
	fitDoctor(&b)
	enc, _ := json.Marshal(b)
	if len(enc) > relay.MaxBugBody || !strings.HasSuffix(b.Doctor, "THE END") || len(b.Doctor) < 20<<10 {
		t.Fatalf("encoded %d, doctor %d", len(enc), len(b.Doctor))
	}
}

// A relay from before reports answers 404 with no word of reports.
func TestSendBugOldRelay(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	_, err := sendBug("ws"+strings.TrimPrefix(srv.URL, "http"), strings.Repeat("a", 32), relay.Bug{Text: "x"})
	if err == nil || !strings.Contains(err.Error(), "may be an older one") {
		t.Fatalf("old relay: %v", err)
	}
}
