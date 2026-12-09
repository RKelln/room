package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/relay"
)

func TestCloseCommand(t *testing.T) {
	file := filepath.Join(t.TempDir(), "closed.txt")
	code := "maple-river-stone-lamp-cedar-otter"
	r, err := keys.DeriveRoom(code)
	if err != nil {
		t.Fatal(err)
	}
	// A code as words, as it is printed on the table sheet.
	if err := cmdClose([]string{"maple", "river", "stone", "lamp", "cedar", "otter", "--closed", file}); err != nil {
		t.Fatal(err)
	}
	if err := cmdClose([]string{code, "--closed", file}); err != nil { // twice is once
		t.Fatal(err)
	}
	b, _ := os.ReadFile(file)
	if ids, all, bad := relay.ParseClosed(string(b)); !ids[r.ID] || len(ids) != 1 || all || bad != nil || strings.Count(string(b), "\n") != 1 {
		t.Fatalf("file: %q", b)
	}
	if strings.Contains(string(b), "maple") {
		t.Fatal("the team code was written to the file")
	}
	if err := cmdClose([]string{"all", "--closed", file}); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(file)
	if _, all, _ := relay.ParseClosed(string(b)); !all {
		t.Fatalf("all not written: %q", b)
	}
	if cmdClose([]string{"--closed", file}) == nil || cmdClose([]string{"all"}) == nil || cmdClose([]string{"two words", "--closed", file}) == nil {
		t.Fatal("a missing room or file was accepted")
	}
}
