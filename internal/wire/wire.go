// Package wire is what peers say to each other, inside the encryption.
//
// The protocol carries state, not events: a peer repeats what it holds
// ("have"), and anyone missing something asks for it ("want") and gets it
// ("data"). Only manifests are signed. Everything else is checked against a
// signed manifest before it is believed.
package wire

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/safepath"
)

const (
	Version = 1

	// MaxFrame is the largest frame the relay forwards, including its 8-byte
	// address header.
	MaxFrame = 64 << 10
	// ChunkSize is how many raw bytes go in one data message. Base64 and the
	// envelope must still fit in MaxFrame.
	ChunkSize = 32 << 10
	// MaxLog caps one author's log.
	MaxLog = 4 << 20
	// MaxAuthors caps how many authors one room may hold.
	MaxAuthors = 64

	// Shared folder limits, enforced by the receiver as well as the sender.
	MaxFile      = 25 << 20
	MaxRoomBytes = 500 << 20
	MaxFiles     = 5000
	// MaxAnc is how many ancestor hashes a file version carries.
	MaxAnc = 8
	// PageBudget is roughly how many bytes of JSON one index or ver message
	// may carry, so the sealed frame stays under MaxFrame.
	PageBudget = 40 << 10
	// MaxPerMsg caps list lengths in one message, before anything else looks.
	MaxPerMsg = 2000

	// CloseRoomClosed is the WebSocket close status the relay sends to the
	// connections of a room the operator has closed for good. Peers retire
	// on this status only; every other close is waited out. A handshake to a
	// closed room is answered with HTTP 410 Gone, which older peers know.
	CloseRoomClosed = 4410
)

// Refusal codes. They appear in the log file and in `room doctor`.
const (
	EPath  = "E-PATH"  // a name or path that is not allowed
	ESig   = "E-SIG"   // a bad signature, or a key that does not match the name
	EQuota = "E-QUOTA" // too big, or too many
	EHash  = "E-HASH"  // bytes that do not match the signed hash
	EProto = "E-PROTO" // a message that makes no sense
	ERoom  = "E-ROOM"  // from another room, or another protocol version
)

// Refused is an error with a refusal code.
type Refused struct {
	Code string
	Why  string
}

func (e *Refused) Error() string { return e.Code + ": " + e.Why }

func refuse(code, format string, a ...any) error {
	return &Refused{Code: code, Why: fmt.Sprintf(format, a...)}
}

var progRE = regexp.MustCompile(`^[0-9A-Za-z.+-]{0,32}$`)

// Manifest is one author's signed statement of what they have published.
// Seq only goes up; a receiver ignores anything older than what it has.
type Manifest struct {
	V      int    `json:"v"`
	Room   string `json:"room"`
	Name   string `json:"name"`
	Seq    int64  `json:"seq"`
	LogLen int64  `json:"log_len"`
	LogSHA string `json:"log_sha"`        // hex sha256 of the first LogLen bytes
	Prog   string `json:"prog,omitempty"` // the author's program version, for a warning only
}

// Envelope is a payload with the key that signed it. It can be stored and
// passed on by anyone, and still be verified.
type Envelope struct {
	Pub     []byte `json:"pub"`
	Sig     []byte `json:"sig"`
	Payload []byte `json:"payload"`
}

// SignManifest signs m as dev.
func SignManifest(dev *keys.Device, m Manifest) (Envelope, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{Pub: dev.Pub, Sig: dev.Sign(b), Payload: b}, nil
}

// VerifyManifest checks the signature and every field, and returns the
// manifest with the id (name-tag) its key is entitled to.
func VerifyManifest(env Envelope, roomID string) (Manifest, string, error) {
	var m Manifest
	if len(env.Pub) != ed25519.PublicKeySize || len(env.Sig) != ed25519.SignatureSize {
		return m, "", refuse(ESig, "malformed key or signature")
	}
	if len(env.Payload) > 4<<10 {
		return m, "", refuse(EQuota, "manifest too large")
	}
	if !ed25519.Verify(ed25519.PublicKey(env.Pub), env.Payload, env.Sig) {
		return m, "", refuse(ESig, "signature does not verify")
	}
	if err := json.Unmarshal(env.Payload, &m); err != nil {
		return m, "", refuse(EProto, "manifest is not valid JSON")
	}
	if m.V != Version || m.Room != roomID {
		return m, "", refuse(ERoom, "manifest is for another room or version")
	}
	if !keys.ValidName(m.Name) {
		return m, "", refuse(EPath, "name is not allowed")
	}
	if m.LogLen < 0 || m.LogLen > MaxLog {
		return m, "", refuse(EQuota, "log length %d is outside 0..%d", m.LogLen, MaxLog)
	}
	if len(m.LogSHA) != 64 {
		return m, "", refuse(EProto, "malformed hash")
	}
	if !progRE.MatchString(m.Prog) {
		m.Prog = "" // only ever a warning: an odd version must not stop a log syncing
	}
	id := keys.ID(m.Name, ed25519.PublicKey(env.Pub))
	if !keys.ValidID(id) {
		return m, "", refuse(EPath, "id is not allowed")
	}
	return m, id, nil
}

// FileVer is one version of one shared file, signed by the machine that made
// it. Which version wins is decided by (Seq, author id), higher first.
type FileVer struct {
	K       string   `json:"k"` // always "file", so it is never mistaken for a Manifest
	V       int      `json:"v"`
	Room    string   `json:"room"`
	Name    string   `json:"name"` // author's display name; author id = keys.ID(Name, pub)
	Path    string   `json:"path"`
	SHA     string   `json:"sha,omitempty"` // hex sha256 of the content; "" when Deleted
	Size    int64    `json:"size"`
	Deleted bool     `json:"deleted,omitempty"`
	Exec    bool     `json:"exec,omitempty"`
	Seq     int64    `json:"seq"`
	Anc     []string `json:"anc,omitempty"` // recent ancestor SHAs, newest first
}

// SignFileVer signs v as dev.
func SignFileVer(dev *keys.Device, v FileVer) (Envelope, error) {
	v.K = "file"
	b, err := json.Marshal(v)
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{Pub: dev.Pub, Sig: dev.Sign(b), Payload: b}, nil
}

func isHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// VerifyFileVer checks the signature and every field, including the path,
// and returns the version with its author id.
func VerifyFileVer(env Envelope, roomID string) (FileVer, string, error) {
	var v FileVer
	if len(env.Pub) != ed25519.PublicKeySize || len(env.Sig) != ed25519.SignatureSize {
		return v, "", refuse(ESig, "malformed key or signature")
	}
	if len(env.Payload) > 4<<10 {
		return v, "", refuse(EQuota, "file version too large")
	}
	if !ed25519.Verify(ed25519.PublicKey(env.Pub), env.Payload, env.Sig) {
		return v, "", refuse(ESig, "signature does not verify")
	}
	if err := json.Unmarshal(env.Payload, &v); err != nil || v.K != "file" {
		return v, "", refuse(EProto, "not a file version")
	}
	if v.V != Version || v.Room != roomID {
		return v, "", refuse(ERoom, "file version is for another room or version")
	}
	if !keys.ValidName(v.Name) {
		return v, "", refuse(EPath, "name is not allowed")
	}
	if err := safepath.Check(v.Path); err != nil {
		return v, "", refuse(EPath, "%q: %v", v.Path, err)
	}
	if safepath.Builtin(v.Path) {
		return v, "", refuse(EPath, "%q is never synced", v.Path)
	}
	if v.Seq <= 0 || len(v.Anc) > MaxAnc {
		return v, "", refuse(EProto, "impossible seq or ancestry")
	}
	for _, a := range v.Anc {
		if !isHash(a) {
			return v, "", refuse(EProto, "malformed ancestor hash")
		}
	}
	if v.Deleted {
		if v.SHA != "" || v.Size != 0 || v.Exec {
			return v, "", refuse(EProto, "a delete that carries content")
		}
	} else {
		if v.Size < 0 || v.Size > MaxFile {
			return v, "", refuse(EQuota, "%q: size %d is outside 0..%d", v.Path, v.Size, MaxFile)
		}
		if !isHash(v.SHA) {
			return v, "", refuse(EProto, "malformed hash")
		}
	}
	id := keys.ID(v.Name, ed25519.PublicKey(env.Pub))
	if !keys.ValidID(id) {
		return v, "", refuse(EPath, "id is not allowed")
	}
	return v, id, nil
}

// IndexEntry is one line of a peer's file index: which version of a path it holds.
type IndexEntry struct {
	P string `json:"p"` // path
	S int64  `json:"s"` // seq
	A string `json:"a"` // author id
}

// Msg is one decrypted message between peers.
type Msg struct {
	V int    `json:"v"`
	T string `json:"t"` // "have", "want", "data"

	// have: signed manifests this peer knows, and how many bytes of each
	// author's log it actually holds.
	Have []Envelope       `json:"have,omitempty"`
	Held map[string]int64 `json:"held,omitempty"`

	// want: bytes [Off, End) of Author's log.
	// data: Data is the bytes starting at Off, of a transfer that ends at End.
	Author string `json:"author,omitempty"`
	Off    int64  `json:"off,omitempty"`
	End    int64  `json:"end,omitempty"`
	Data   []byte `json:"data,omitempty"`

	// Shared files.
	// have: State is a hash over every file head this peer holds.
	// want-index -> index: Index is one page of the peer's heads; Last marks the final page.
	// want-ver -> ver: Paths asked for; Vers are signed FileVer envelopes.
	// want-blob -> blob: Path and SHA name the content; Off/End/Data as for logs.
	State string       `json:"state,omitempty"`
	Index []IndexEntry `json:"index,omitempty"`
	Last  bool         `json:"last,omitempty"`
	Paths []string     `json:"paths,omitempty"`
	Vers  []Envelope   `json:"vers,omitempty"`
	Path  string       `json:"path,omitempty"`
	SHA   string       `json:"sha,omitempty"`
}

// Decode parses one decrypted message and checks its shape. Every list is
// bounded here; paths and signatures are checked by whoever uses them.
func Decode(plain []byte) (Msg, error) {
	var m Msg
	if len(plain) > MaxFrame {
		return m, refuse(EQuota, "message too large")
	}
	if err := json.Unmarshal(plain, &m); err != nil {
		return m, refuse(EProto, "unreadable message")
	}
	if m.V != Version {
		return m, refuse(ERoom, "message is from protocol version %d; update room", m.V)
	}
	if len(m.Have) > MaxAuthors || len(m.Held) > MaxAuthors {
		return m, refuse(EQuota, "too many manifests in one message")
	}
	if len(m.Index) > MaxPerMsg || len(m.Paths) > MaxPerMsg || len(m.Vers) > MaxPerMsg {
		return m, refuse(EQuota, "too many entries in one message")
	}
	if len(m.Data) > ChunkSize {
		return m, refuse(EQuota, "chunk too large")
	}
	return m, nil
}
