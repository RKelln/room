package peer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// whoTest writes a room folder by hand: no relay, no peers. Who reads only the
// room folder and ~/.room, which is the point of it.
func whoTest(t *testing.T) (home, dir string) {
	t.Helper()
	home = t.TempDir()
	dir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "log"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(id, line string) {
		p := filepath.Join(dir, LogPath(id))
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(line)
		f.Close()
	}
	write("amira-aaaa1111", "- 09:10 [amira] claimed app/map\n- 12:41 [amira/claude] added ward boundary data -> room/data/wards.geojson\n")
	write("dev-bbbb2222", "- 11:58 [dev] re #dev-1: yes, use the CDN\n")
	return home, dir
}

func TestWhoSnapshot(t *testing.T) {
	home, dir := whoTest(t)

	out, err := Who(home, dir, "dev-bbbb2222", "room", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("who:\n%s", out)

	if strings.Contains(out, "dev #dev-1") {
		t.Fatalf("log line lost its shape:\n%s", out)
	}
	// Newest line first, one line per person: amira's 12:41, not her 09:10.
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var amira, dev = -1, -1
	for i, l := range lines {
		if strings.Contains(l, "[amira/claude]") || strings.Contains(l, "amira/claude") {
			amira = i
		}
		if strings.Contains(l, "dev") && strings.Contains(l, "#dev-1") {
			dev = i
		}
	}
	if amira < 0 || dev < 0 {
		t.Fatalf("both people should be listed:\n%s", out)
	}
	if amira > dev {
		t.Fatalf("newest last line should come first (amira 12:41, dev 11:58):\n%s", out)
	}
	if strings.Contains(out, "ward boundary") == false {
		t.Fatalf("amira's last line is missing:\n%s", out)
	}
	if strings.Contains(out, "claimed app/map") {
		t.Fatalf("who should show the last line only, not older ones:\n%s", out)
	}
	if !strings.Contains(out, "(you)") {
		t.Fatalf("this machine's person should be marked:\n%s", out)
	}
	if strings.Contains(out, "owners:") {
		t.Fatalf("no claim was made in log form here; owners should be empty:\n%s", out)
	}
	if !strings.Contains(out, "not running") {
		t.Fatalf("with no live.json, who must say the copy is not arriving:\n%s", out)
	}
}

func TestWhoShowsOwners(t *testing.T) {
	home, dir := whoTest(t)
	// claim is a log line of a fixed form, so owners() finds it.
	f, err := os.OpenFile(filepath.Join(dir, LogPath("amira-aaaa1111")), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("- 12:45 [amira] claim app/map\n")
	f.Close()

	out, err := Who(home, dir, "dev-bbbb2222", "room", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "owners: room/app/map/: amira") {
		t.Fatalf("owners line missing:\n%s", out)
	}
}

func TestWhoEmptyRoom(t *testing.T) {
	home := t.TempDir()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "log"), 0o755)

	out, err := Who(home, dir, "dev-bbbb2222", "room", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "nobody has written a log line yet") {
		t.Fatalf("an empty room should say so plainly:\n%s", out)
	}
}
