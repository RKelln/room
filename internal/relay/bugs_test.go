package relay

import (
	"bufio"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func post(t *testing.T, url, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b))
}

func TestBugReports(t *testing.T) {
	room, other := strings.Repeat("a", 32), strings.Repeat("b", 32)
	r := New(slog.New(slog.NewTextHandler(io.Discard, nil)), []string{room})
	srv := httptest.NewServer(r)
	defer srv.Close()
	url := srv.URL + "/v1/" + room + "/bug"

	if code, _ := post(t, url, `{"text":"x"}`); code != http.StatusNotFound {
		t.Fatalf("reports off: %d", code)
	}
	path := filepath.Join(t.TempDir(), "bugs.jsonl")
	if err := r.EnableBugs(path); err != nil {
		t.Fatal(err)
	}

	code, id := post(t, url, `{"text":"not connected since 2","name":"Ben","prog":"0.3.1","doctor":"line\u001b[2J"}`)
	if code != http.StatusOK || len(id) != 6 {
		t.Fatalf("report: %d %q", code, id)
	}
	for _, c := range []struct {
		url, body string
		want      int
	}{
		{srv.URL + "/v1/" + other + "/bug", `{"text":"x"}`, http.StatusForbidden},
		{url, `{"text":"  "}`, http.StatusBadRequest},
		{url, `not json`, http.StatusBadRequest},
		{url, `{"text":"` + strings.Repeat("x", 4001) + `"}`, http.StatusBadRequest},
		{url, `{"text":"x","doctor":"` + strings.Repeat("x", MaxBugBody) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		if code, said := post(t, c.url, c.body); code != c.want {
			t.Fatalf("%s %.40s: %d %s", c.url, c.body, code, said)
		}
	}
	if resp, _ := http.Get(url); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", resp.StatusCode)
	}

	// Ten an hour per room, then a polite no.
	for i := 1; i < bugsPerRoom; i++ {
		if code, _ := post(t, url, `{"text":"again"}`); code != http.StatusOK {
			t.Fatalf("report %d: %d", i, code)
		}
	}
	if code, _ := post(t, url, `{"text":"one too many"}`); code != http.StatusTooManyRequests {
		t.Fatalf("over the limit: %d", code)
	}

	f, _ := os.Open(path)
	defer f.Close()
	var lines []storedBug
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.ContainsRune(sc.Text(), '\x1b') {
			t.Fatal("raw escape in the operator's file")
		}
		var b storedBug
		if err := json.Unmarshal(sc.Bytes(), &b); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, b)
	}
	if len(lines) != bugsPerRoom || lines[0].ID != id || lines[0].Room != room[:8] || lines[0].Name != "Ben" || lines[0].Doctor != "line[2J" {
		t.Fatalf("stored: %d lines, first %+v", len(lines), lines[0])
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", fi.Mode())
	}
}

func TestBugPathsAndCleaning(t *testing.T) {
	room := strings.Repeat("a", 32)
	r := New(slog.New(slog.NewTextHandler(io.Discard, nil)), []string{room})
	path := filepath.Join(t.TempDir(), "bugs.jsonl")
	if err := r.EnableBugs(path); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(r)
	defer srv.Close()
	base := srv.URL + "/v1/" + room
	for _, p := range []string{"/bug/bug", "/bug/", "/BUG", "/x/bug"} {
		if code, _ := post(t, base+p, `{"text":"x"}`); code != http.StatusNotFound {
			t.Fatalf("%s: %d", p, code)
		}
	}
	// Moved away while running: the next report makes a new file.
	os.Remove(path)
	if code, _ := post(t, base+"/bug", `{"text":"red \u001b[31m and \u009b2J","doctor":"a\tb\nc\u0007","name":"Ben\u0000"}`); code != http.StatusOK {
		t.Fatalf("after delete: %d", code)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got storedBug
	json.Unmarshal(b, &got)
	if got.Text != "red [31m and 2J" || got.Doctor != "a\tb\nc" || got.Name != "Ben" {
		t.Fatalf("stored %+v", got)
	}
}
