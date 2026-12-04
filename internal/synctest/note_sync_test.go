// Added by the bondarev/fast-note-sync-service fork.

package synctest

import (
	"testing"
	"time"
)

func ago(d time.Duration) int64 { return time.Now().Add(-d).UnixMilli() }

// A write committed in the same millisecond as a sync start must reach that client on its
// next sync: lastTime is that start time, and the write is stamped with it.
func TestWriteInSyncStartMillisecondIsNotMissed(t *testing.T) {
	s := newServer(t)
	mac := s.connect("Mac")
	mac.modify(note{Path: "Same.md", Content: "text", Mtime: ago(time.Hour), Ctime: ago(time.Hour)})

	var stamped int64
	for _, n := range s.listSince(0) {
		if n.Path == "Same.md" {
			stamped = n.UpdatedTimestamp
		}
	}
	if stamped == 0 {
		t.Fatalf("Same.md not listed")
	}
	for _, n := range s.listSince(stamped) {
		if n.Path == "Same.md" {
			return
		}
	}
	t.Fatalf("a note stamped %d is missing from the sync list for lastTime=%d", stamped, stamped)
}
