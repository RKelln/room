package wire

import (
	"encoding/json"
	"testing"

	"github.com/RKelln/room/internal/keys"
)

func FuzzDecode(f *testing.F) {
	f.Add([]byte(`{"v":1,"t":"have","state":"ab"}`))
	f.Add([]byte(`{"v":1,"t":"index","index":[{"p":"a","s":1,"a":"x-00000000"}],"last":true}`))
	f.Add([]byte(`{"v":1,"t":"blob","path":"a","sha":"00","off":0,"end":4,"data":"ZXZpbA=="}`))
	f.Add([]byte(`{"v":2}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := Decode(b)
		if err != nil {
			return
		}
		if m.V != Version || len(m.Data) > ChunkSize || len(m.Vers) > MaxPerMsg || len(m.Index) > MaxPerMsg || len(m.Paths) > MaxPerMsg {
			t.Fatalf("Decode accepted an out-of-bounds message")
		}
	})
}

func FuzzVerifyFileVer(f *testing.F) {
	dev, _ := keys.NewDevice("amira")
	room := "0123456789abcdef0123456789abcdef"
	good, _ := SignFileVer(dev, FileVer{V: Version, Room: room, Name: "amira", Path: "a.txt",
		SHA: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", Seq: 1})
	f.Add(good.Payload)
	f.Add([]byte(`{"k":"file","v":1,"path":"../x"}`))
	f.Fuzz(func(t *testing.T, payload []byte) {
		// Signed honestly, so only the field checks stand between this and disk.
		env := Envelope{Pub: dev.Pub, Sig: dev.Sign(payload), Payload: payload}
		v, _, err := VerifyFileVer(env, room)
		if err != nil {
			return
		}
		if v.Size < 0 || v.Size > MaxFile || len(v.Anc) > MaxAnc || (v.Deleted && v.SHA != "") {
			t.Fatalf("accepted %+v", v)
		}
	})
}

func TestVerifyFileVer(t *testing.T) {
	dev, _ := keys.NewDevice("amira")
	room := "0123456789abcdef0123456789abcdef"
	sha := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	ok := FileVer{V: Version, Room: room, Name: "amira", Path: "app/x.js", SHA: sha, Seq: 5, Anc: []string{sha}}
	cases := map[string]func(*FileVer){
		"ok":            func(*FileVer) {},
		"other room":    func(v *FileVer) { v.Room = "ff" },
		"bad path":      func(v *FileVer) { v.Path = "../x" },
		"builtin":       func(v *FileVer) { v.Path = "a/CLAUDE.md" },
		"too big":       func(v *FileVer) { v.Size = MaxFile + 1 },
		"negative size": func(v *FileVer) { v.Size = -1 },
		"bad sha":       func(v *FileVer) { v.SHA = "xyz" },
		"zero seq":      func(v *FileVer) { v.Seq = 0 },
		"delete w/ sha": func(v *FileVer) { v.Deleted = true },
		"long anc":      func(v *FileVer) { v.Anc = make([]string, MaxAnc+1) },
	}
	for name, mut := range cases {
		v := ok
		mut(&v)
		env, _ := SignFileVer(dev, v)
		_, _, err := VerifyFileVer(env, room)
		if (err == nil) != (name == "ok") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// Tampering with a signed payload breaks the signature.
	env, _ := SignFileVer(dev, ok)
	var m map[string]any
	json.Unmarshal(env.Payload, &m)
	m["path"] = "other.js"
	env.Payload, _ = json.Marshal(m)
	if _, _, err := VerifyFileVer(env, room); err == nil {
		t.Error("tampered payload accepted")
	}
}

// The program version is only shown in a warning. An odd one is dropped, not
// refused, so it can never stop a log syncing or reach a terminal.
func TestManifestProg(t *testing.T) {
	dev, _ := keys.NewDevice("amira")
	room := "0123456789abcdef0123456789abcdef"
	sha := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	for prog, ok := range map[string]bool{"": true, "0.3.1": true, "v0.3.1-rc1+abc": true, "0.3.1\x1b[2J": false, "a b": false, "0123456789012345678901234567890123": false} {
		env, _ := SignManifest(dev, Manifest{V: Version, Room: room, Name: "amira", Seq: 1, LogSHA: sha, Prog: prog})
		m, _, err := VerifyManifest(env, room)
		if want := map[bool]string{true: prog}[ok]; err != nil || m.Prog != want {
			t.Fatalf("prog %q: err %v", prog, err)
		}
	}
	// A manifest from a program that does not know the field still verifies.
	old := []byte(`{"v":1,"room":"` + room + `","name":"amira","seq":1,"log_len":0,"log_sha":"` + sha + `"}`)
	if _, _, err := VerifyManifest(Envelope{Pub: dev.Pub, Sig: dev.Sign(old), Payload: old}, room); err != nil {
		t.Fatal(err)
	}
}
