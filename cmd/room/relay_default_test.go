package main

import (
	"strings"
	"testing"
)

func TestPickRelay(t *testing.T) {
	for _, c := range []struct {
		flag, env, saved, builtIn, want string
	}{
		{"f", "e", "s", "b", "f"},
		{"", "e", "s", "b", "e"},
		{"", "", "s", "b", "s"},
		{"", "", "", "b", "b"},
		{"", "", "", "", ""},
	} {
		if got := pickRelay(c.flag, c.env, c.saved, c.builtIn); got != c.want {
			t.Errorf("%+v: got %q", c, got)
		}
	}
}

// With no relay anywhere, join says so and changes nothing.
func TestJoinWithNoRelay(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("ROOM_HOME", home)
	t.Setenv("ROOM_RELAY", "")
	t.Chdir(project)
	err := cmdJoin([]string{"alpha-bravo-charlie-delta-echo-foxtrot", "--as", "amira"})
	if err == nil || !strings.Contains(err.Error(), "--relay") {
		t.Fatalf("%v", err)
	}
	for _, dir := range []string{home, project} {
		if left := countFiles(dir); left != 0 {
			t.Errorf("%s: %d files written", dir, left)
		}
	}
}
