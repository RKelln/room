package safepath

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCheck(t *testing.T) {
	ok := []string{
		"app/index.html", "data/wards 2024.geojson", "été.txt", ".gitignore",
		"a/b/.roomignore", "src/README.md", "logs/x", "history2/x", "console.txt",
		"COM10", "a/b/c/d/e/f/g/h/i/j/k/l/m/n/o/p", ".env", "日本語/ファイル.txt",
	}
	for _, p := range ok {
		if err := Check(p); err != nil {
			t.Errorf("Check(%q) = %v, want nil", p, err)
		}
	}
	bad := map[string]string{
		"empty":          "",
		"too long":       strings.Repeat("a/", 200) + "a",
		"17 segments":    strings.Repeat("a/", 16) + "a",
		"invalid utf8":   "a/\xff",
		"NFD":            "é.txt",
		"backslash":      `a\b`,
		"colon":          "a:b",
		"NUL byte":       "a\x00b",
		"newline":        "a\nb",
		"DEL":            "a\x7fb",
		"C1":             "a\u0085b",
		"star":           "a*b",
		"question":       "a?b",
		"quote":          `a"b`,
		"lt":             "a<b",
		"gt":             "a>b",
		"pipe":           "a|b",
		"absolute":       "/etc/passwd",
		"dotdot":         "../x",
		"dotdot mid":     "a/../x",
		"dot":            "a/./x",
		"trailing slash": "a/",
		"double slash":   "a//b",
		"long segment":   strings.Repeat("a", 256),
		"ends in dot":    "a/b.",
		"ends in space":  "a/b ",
		"CON":            "CON",
		"con lower":      "a/con",
		"CON.txt":        "CON.txt",
		"con.tar.gz":     "x/con.tar.gz",
		"NUL":            "nul",
		"AUX":            "aux.c",
		"PRN":            "prn",
		"COM1":           "COM1",
		"com9.txt":       "com9.txt",
		"LPT1":           "LPT1",
		"lpt9.x":         "a/lpt9.x",
		"CON space ext":  "CON .txt",
		"log top":        "log/ann.md",
		"LOG top":        "LOG/x",
		"history top":    "history/x",
		"History":        "History",
		"README":         "README.md",
		"readme lower":   "readme.md",
	}
	for name, p := range bad {
		if err := Check(p); err == nil {
			t.Errorf("%s: Check(%q) = nil, want error", name, p)
		}
	}
	// 255-byte segment is fine, 256 is not.
	if err := Check(strings.Repeat("a", 255)); err != nil {
		t.Errorf("255-byte segment: %v", err)
	}
}

func TestBuiltin(t *testing.T) {
	cases := map[string]bool{
		"app/index.html":      false,
		".gitignore":          false,
		"a/b/.roomignore":     false,
		"a/b/.GitIgnore":      false,
		".gitignore/x":        true, // not final
		".roomignore/x":       true,
		".env":                true,
		"a/.git/config":       true,
		".ssh/x":              true,
		"a/.hidden":           true,
		"node_modules/x":      true,
		"a/Node_Modules/x":    true,
		"a/__pycache__/x.pyc": true,
		"venv/bin/python":     true,
		"a/.venv/x":           true,
		"myvenv/x":            false,
		"AGENTS.md":           true,
		"sub/CLAUDE.md":       true,
		"a/b/gemini.md":       true,
		".cursorrules":        true,
		"a/.CursorRules":      true,
		"AGENTS.md/x":         false, // only a final segment
		"notes/agents.txt":    false,
		"CLAUDE.md.bak":       false,
	}
	for p, want := range cases {
		if got := Builtin(p); got != want {
			t.Errorf("Builtin(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestFold(t *testing.T) {
	same := [][2]string{
		{"App/Index.HTML", "app/index.html"},
		{"été.txt", "été.TXT"}, // NFD vs NFC
		{"Straße", "STRASSE"},
	}
	for _, c := range same {
		if Fold(c[0]) != Fold(c[1]) {
			t.Errorf("Fold(%q)=%q != Fold(%q)=%q", c[0], Fold(c[0]), c[1], Fold(c[1]))
		}
	}
	if Fold("a/b") == Fold("a/c") {
		t.Error("different paths folded together")
	}
	if Fold("a/b") == Fold("ab") {
		t.Error("slash lost")
	}
}

func ig(files map[string]string) *Ignore {
	m := map[string][]byte{}
	for k, v := range files {
		m[k] = []byte(v)
	}
	return NewIgnore(m)
}

func TestIgnore(t *testing.T) {
	type c struct {
		path string
		want bool
	}
	tests := []struct {
		name  string
		files map[string]string
		cases []c
	}{
		{"directory pattern", map[string]string{".gitignore": "build/\n"}, []c{
			{"build/x.o", true}, {"a/build/x.o", true}, {"a/b/build/c/d", true},
			{"build", false}, // a file named build is not a directory
			{"rebuild/x", false}, {"src/main.go", false},
		}},
		{"negation", map[string]string{".gitignore": "*.log\n!keep.log\n"}, []c{
			{"a.log", true}, {"x/y/a.log", true}, {"keep.log", false}, {"x/keep.log", false},
		}},
		{"anchored", map[string]string{".gitignore": "/dist\n"}, []c{
			{"dist", true}, {"dist/x", true}, {"a/dist/x", false}, {"a/dist", false},
		}},
		{"slash in middle anchors", map[string]string{".gitignore": "doc/frotz\n"}, []c{
			{"doc/frotz", true}, {"a/doc/frotz", false},
		}},
		{"double star", map[string]string{".gitignore": "**/x\na/**/b\nc/**\n"}, []c{
			{"x", true}, {"p/q/x", true}, {"a/b", true}, {"a/m/n/b", true}, {"a/m/c", false},
			{"c/anything", true}, {"c", false},
		}},
		{"glob chars", map[string]string{".gitignore": "a?c\n[xy].txt\nfoo*bar\n"}, []c{
			{"abc", true}, {"ac", false}, {"x.txt", true}, {"z.txt", false},
			{"fooXbar", true}, {"d/foobar", true},
		}},
		{"comments blanks escapes", map[string]string{".gitignore": "# nope\n\n\\#hash\n\\!bang\n"}, []c{
			{"nope", false}, {"#hash", true}, {"!bang", true},
		}},
		{"crlf and trailing space", map[string]string{".gitignore": "a.tmp \r\nb.tmp\r\n"}, []c{
			{"a.tmp", true}, {"b.tmp", true},
		}},
		{"ancestor ignored beats negation", map[string]string{".gitignore": "build/\n!build/keep\n!keep\n"}, []c{
			{"build/keep", true}, {"keep", false},
		}},
		{"re-include dir then file", map[string]string{".gitignore": "*\n!src\n!src/*.go\n"}, []c{
			{"src/a.go", false}, {"src/a.txt", true}, {"top.txt", true},
		}},
		{"nested files", map[string]string{
			".gitignore":         "*.tmp\n",
			"app/.gitignore":     "!keep.tmp\n/local\n",
			"app/.roomignore":    "secret.txt\n",
			"app/sub/.gitignore": "*.out\n",
		}, []c{
			{"a.tmp", true}, {"app/a.tmp", true}, {"app/keep.tmp", false}, {"keep.tmp", true},
			{"app/local", true}, {"app/x/local", false}, {"local", false}, {"x/local", false},
			{"app/secret.txt", true}, {"secret.txt", false}, {"other/secret.txt", false},
			{"app/sub/a.out", true}, {"app/a.out", false}, {"a.out", false},
		}},
		{"roomignore after gitignore", map[string]string{".gitignore": "!x.txt\n", ".roomignore": "x.txt\n"}, []c{
			{"x.txt", true},
		}},
		{"roomignore only", map[string]string{"a/.roomignore": "*.bak\n"}, []c{
			{"a/b.bak", true}, {"b.bak", false},
		}},
	}
	for _, tt := range tests {
		i := ig(tt.files)
		for _, c := range tt.cases {
			if got := i.Ignored(c.path); got != c.want {
				t.Errorf("%s: Ignored(%q) = %v, want %v", tt.name, c.path, got, c.want)
			}
		}
	}
	var nilIg *Ignore
	if nilIg.Ignored("a") {
		t.Error("nil Ignore ignored something")
	}
	if NewIgnore(nil).Ignored("a") {
		t.Error("empty Ignore ignored something")
	}
}

func FuzzCheck(f *testing.F) {
	for _, s := range []string{"", "a", "app/index.html", "../x", "/x", `a\b`, "CON.txt", "é", "a//b", "log/x", "README.md"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		if Check(p) != nil {
			return
		}
		// "a..b" is a legal name; what must never get through is a ".." segment.
		if strings.Contains("/"+p+"/", "/../") || strings.HasPrefix(p, "/") || strings.Contains(p, `\`) ||
			!utf8.ValidString(p) || len(p) > MaxPath {
			t.Fatalf("Check accepted %q", p)
		}
		_ = Builtin(p)
		_ = Fold(p)
	})
}

func TestIgnoredDir(t *testing.T) {
	ig := NewIgnore(map[string][]byte{".gitignore": []byte("/a/room/\nbuild\n"), "x/.gitignore": []byte("keep/\n")})
	for p, want := range map[string]bool{
		"a/room": true, "a/room2": false, "b/a/room": false, "build/x": true, "x/keep": true, "keep": false,
	} {
		if got := ig.IgnoredDir(p); got != want {
			t.Errorf("IgnoredDir(%q) = %v, want %v", p, got, want)
		}
	}
}
