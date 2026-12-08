package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestAllowedRooms(t *testing.T) {
	t.Setenv("ROOM_IDS", "aa, bb\ncc,")
	if got, err := allowedRooms(""); err != nil || !slices.Equal(got, []string{"aa", "bb", "cc"}) {
		t.Fatal(got, err)
	}
	file := filepath.Join(t.TempDir(), "rooms.txt")
	os.WriteFile(file, []byte("# today\ndd\n"), 0o600)
	if got, err := allowedRooms(file); err != nil || !slices.Equal(got, []string{"dd"}) {
		t.Fatal("the file wins:", got, err)
	}
	t.Setenv("ROOM_IDS", "")
	if got, err := allowedRooms(""); err == nil {
		t.Fatal("empty ROOM_IDS must not open the relay:", got)
	}
	os.Unsetenv("ROOM_IDS")
	if got, err := allowedRooms(""); err != nil || got != nil {
		t.Fatal(got, err)
	}
}
