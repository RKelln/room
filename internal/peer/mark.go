package peer

// A shared folder remembers which room it has been in, so that it is not
// carried into another one by mistake. The mark is a dot file, which is never
// shared, and holds the room id (what the relay sees), not the code. It is
// written only once the relay has accepted the connection, so a mistyped code
// or a join with no network leaves no mark.

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/RKelln/room/internal/keys"
)

const folderMark = ".room-id"

// OtherRoom reports whether the shared folder dir has been in a room other
// than the one code opens.
func OtherRoom(dir, code string) bool {
	b, err := os.ReadFile(filepath.Join(dir, folderMark))
	if err != nil {
		return false
	}
	room, err := keys.DeriveRoom(code)
	return err == nil && strings.TrimSpace(string(b)) != room.ID
}

func (p *Peer) markFolder() {
	if err := p.root.WriteFile(folderMark, []byte(p.room.ID+"\n"), 0o644); err != nil {
		p.log.Warn("could not mark the shared folder", "err", err)
	}
}
