// Package keys holds the two kinds of secret in a room: the team code that
// every member shares (room id + content key), and the per-machine signing key
// that says which machine wrote what.
package keys

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

const (
	salt         = "room/v1"
	minCodeWords = 4
)

// Room is what a team code turns into. ID is shown to the relay; the content
// key never leaves the machine.
type Room struct {
	ID   string
	aead cipher.AEAD
}

// NormalizeCode makes "Tiger  maple-Seven" and "tiger-maple-seven" the same
// code. Anything that is not a letter or a digit separates words, so commas,
// quotes, a full stop, or the long dash a word processor makes of "-" do not
// change the code.
func NormalizeCode(s string) string {
	f := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	return strings.Join(f, "-")
}

// DeriveRoom turns a team code into the room id and the content key.
// Primitives are HKDF-SHA256 and AES-256-GCM so a browser can do the same.
func DeriveRoom(code string) (*Room, error) {
	code = NormalizeCode(code)
	if strings.Count(code, "-")+1 < minCodeWords {
		return nil, fmt.Errorf("the team code should be at least %d words", minCodeWords)
	}
	id, err := hkdf.Key(sha256.New, []byte(code), []byte(salt), "room-id", 16)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, []byte(code), []byte(salt), "content-key", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Room{ID: hex.EncodeToString(id), aead: aead}, nil
}

// Seal encrypts one frame: 12-byte random nonce, then ciphertext. The room id
// is bound in as associated data.
func (r *Room) Seal(plain []byte) []byte {
	nonce := make([]byte, r.aead.NonceSize(), r.aead.NonceSize()+len(plain)+r.aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		panic(err) // no randomness: nothing safe to do
	}
	return r.aead.Seal(nonce, nonce, plain, []byte(r.ID))
}

// Open reverses Seal.
func (r *Room) Open(frame []byte) ([]byte, error) {
	n := r.aead.NonceSize()
	if len(frame) < n+r.aead.Overhead() {
		return nil, errors.New("frame too short")
	}
	return r.aead.Open(nil, frame[:n], frame[n:], []byte(r.ID))
}

// Device is this machine's signing identity.
type Device struct {
	Name string
	Pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

var (
	nameRE = regexp.MustCompile(`^[a-z][a-z0-9]{0,19}$`)
	idRE   = regexp.MustCompile(`^[a-z][a-z0-9]{0,19}-[0-9a-f]{8}$`)
)

// ValidName reports whether a display name is safe to use in a file name.
func ValidName(name string) bool { return nameRE.MatchString(name) }

// ValidID reports whether s has the exact shape of a name-tag id. Every path
// room writes for a peer is built from an id that passed this check.
func ValidID(s string) bool { return idRE.MatchString(s) }

// A person has two names. The display name is what they typed, and is only
// ever text: in log lines, status and page.md. The name in ids, file names,
// ask tags and signatures is the plain form CleanName makes from it, which is
// safe on every filesystem, including those that ignore capitals.

const maxDisplay = 30 // runes

// DisplayName keeps a name as typed, minus what would break a log line:
// control characters, the brackets around the name, and the "/" before an
// agent's label.
func DisplayName(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.Join(strings.Fields(norm.NFC.String(s)), " ") {
		if !unicode.IsPrint(r) || strings.ContainsRune(`[]/\<>`, r) {
			continue
		}
		b.WriteRune(r)
		if n++; n == maxDisplay {
			break
		}
	}
	return strings.Trim(b.String(), ` "'`)
}

// FallbackName is the plain name of someone whose name has no Latin letters.
// The key tag in their id still tells them apart.
const FallbackName = "member"

// CleanName turns what a person typed into a valid name, or "" if nothing is
// left. Accents are dropped: "Zoë" is "zoe".
func CleanName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(norm.NFD.String(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9' && b.Len() > 0) {
			b.WriteRune(r)
		}
		if b.Len() == 20 {
			break
		}
	}
	return b.String()
}

// Tag is the eight hex characters that tie a folder name to a public key.
func Tag(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:4])
}

// ID is name-tag, e.g. amira-3f9a1c07.
func ID(name string, pub ed25519.PublicKey) string { return name + "-" + Tag(pub) }

// ID of this device.
func (d *Device) ID() string { return ID(d.Name, d.Pub) }

// Sign signs msg with this machine's key.
func (d *Device) Sign(msg []byte) []byte { return ed25519.Sign(d.priv, msg) }

// NewDevice makes a fresh identity without touching disk.
func NewDevice(name string) (*Device, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("name %q must be 1 to 20 lowercase letters or digits, starting with a letter", name)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Device{Name: name, Pub: pub, priv: priv}, nil
}

// LoadOrCreateDevice reads the key file at path, or makes one (mode 0600).
func LoadOrCreateDevice(path, name string) (*Device, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("name %q must be 1 to 20 lowercase letters or digits, starting with a letter", name)
	}
	if b, err := os.ReadFile(path); err == nil {
		seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, fmt.Errorf("key file %s is damaged", path)
		}
		priv := ed25519.NewKeyFromSeed(seed)
		return &Device{Name: name, Pub: priv.Public().(ed25519.PublicKey), priv: priv}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	d, err := NewDevice(name)
	if err != nil {
		return nil, err
	}
	seed := base64.StdEncoding.EncodeToString(d.priv.Seed())
	if err := os.WriteFile(path, []byte(seed+"\n"), 0o600); err != nil {
		return nil, err
	}
	return d, nil
}
