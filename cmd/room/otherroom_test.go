package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSetAsideNeverOverwrites(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "room")
	for i, want := range []string{"room-earlier", "room-earlier-2"} {
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "n"), []byte{byte('0' + i)}, 0o644)
		got, err := setAside(dir)
		if err != nil || filepath.Base(got) != want {
			t.Fatalf("%q %v, want %q", got, err, want)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(dir), "room-earlier", "n")); string(b) != "0" {
		t.Errorf("the first one was changed: %q", b)
	}
	a, err := parseJoin([]string{"alpha", "bravo", "--as", "Ana", "--fresh"})
	if err != nil || !a.fresh || a.name != "Ana" || a.code != "alpha-bravo" {
		t.Errorf("%+v %v", a, err)
	}
}
