// Added by the bondarev/fast-note-sync-service fork.

package synctest

import (
	"testing"
	"time"
)

func ago(d time.Duration) int64 { return time.Now().Add(-d).UnixMilli() }

// A note created on the phone while the server was unreachable must be uploaded on reconnect,
// even when the server holds a deleted record at the same path. iOS names every new note
// "Untitled.md" and renames it once the title is typed, so such records are routine.
func TestOfflineCreatedNoteIsUploadedOverOlderDeleteRecord(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fullSync bool
	}{
		{"incremental sync", false},
		{"full sync", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t)
			phone := s.connect("iPhone")
			last := phone.sync(0, nil, nil).LastTime

			// The Mac starts a note and gives it a title: the server keeps a delete record
			// for "Untitled.md".
			mac := s.connect("Mac")
			mac.modify(note{Path: "Untitled.md", Content: "draft", Mtime: ago(time.Hour), Ctime: ago(time.Hour)})
			mac.rename("Untitled.md", "Plan.md")

			// The server goes away; the phone creates its own "Untitled.md" and reconnects.
			offline := note{Path: "Untitled.md", Content: "written while offline", Mtime: ago(time.Minute), Ctime: ago(time.Minute)}
			phone = s.connect("iPhone-reconnected")
			lastTime := last
			if tc.fullSync {
				lastTime = 0
			}
			res := phone.sync(lastTime, []note{offline}, nil)

			if got := res.Actions["Untitled.md"]; got != "NoteSyncNeedPush" {
				t.Fatalf("server answered %q for the note created offline, want NoteSyncNeedPush (all: %v)", got, res.Actions)
			}
			// The plugin answers NeedPush with an upload; the note must end up live.
			phone.modify(offline)
			if !s.liveNote("Untitled.md") {
				t.Fatalf("the note created offline is not live on the server after its upload")
			}
		})
	}
}

// A delete made on another device still reaches a device that holds the same, unchanged copy.
func TestDeleteStillReachesDeviceWithUnchangedCopy(t *testing.T) {
	s := newServer(t)
	old := note{Path: "Old.md", Content: "old text", Mtime: ago(48 * time.Hour), Ctime: ago(48 * time.Hour)}
	mac := s.connect("Mac")
	mac.modify(old)

	phone := s.connect("iPhone")
	last := phone.sync(0, []note{old}, nil).LastTime

	if !s.liveNote("Old.md") {
		t.Fatalf("Old.md is not live before the delete")
	}
	mac.remove("Old.md")
	if s.liveNote("Old.md") {
		t.Fatalf("Old.md is still live after the delete")
	}

	phone = s.connect("iPhone-reconnected")
	for _, lastTime := range []int64{last, 0} {
		res := phone.sync(lastTime, []note{old}, nil)
		if got := res.Actions["Old.md"]; got != "NoteSyncDelete" {
			t.Fatalf("lastTime=%d: server answered %q for a deleted note, want NoteSyncDelete (all: %v)", lastTime, got, res.Actions)
		}
	}
}

// Deletes must not come back after their records are purged by soft-delete retention: a device
// that was offline longer than the retention period still has to receive them.
func TestPurgedDeleteIsNotResurrectedByLongOfflineDevice(t *testing.T) {
	s := newServer(t)
	gone := note{Path: "Gone.md", Content: "deleted elsewhere", Mtime: ago(30 * 24 * time.Hour), Ctime: ago(30 * 24 * time.Hour)}
	kept := note{Path: "Kept.md", Content: "still here", Mtime: ago(30 * 24 * time.Hour), Ctime: ago(30 * 24 * time.Hour)}
	mac := s.connect("Mac")
	mac.modify(gone)
	mac.modify(kept)

	phone := s.connect("Android")
	last := phone.sync(0, []note{gone, kept}, nil).LastTime

	mac.remove("Gone.md")
	s.purgeDeleted()

	// Created on the phone while it was offline: must still be uploaded.
	fresh := note{Path: "Fresh.md", Content: "new while offline", Mtime: ago(time.Minute), Ctime: ago(time.Minute)}

	phone = s.connect("Android-reconnected")
	for _, lastTime := range []int64{last, 0} {
		res := phone.sync(lastTime, []note{gone, kept, fresh}, nil)
		if got := res.Actions["Gone.md"]; got != "NoteSyncDelete" {
			t.Fatalf("lastTime=%d: server answered %q for a note deleted before the purge, want NoteSyncDelete (all: %v)", lastTime, got, res.Actions)
		}
		if got := res.Actions["Fresh.md"]; got != "NoteSyncNeedPush" {
			t.Fatalf("lastTime=%d: server answered %q for a note created offline, want NoteSyncNeedPush (all: %v)", lastTime, got, res.Actions)
		}
		if got := res.Actions["Kept.md"]; got == "NoteSyncDelete" {
			t.Fatalf("lastTime=%d: server told the device to delete a live note", lastTime)
		}
	}
	if s.liveNote("Gone.md") {
		t.Fatalf("Gone.md is live on the server again")
	}
}

// A copy edited on the long-offline device is kept and uploaded, as it would be
// while the delete record still existed.
func TestPurgedDeleteKeepsCopyEditedOffline(t *testing.T) {
	s := newServer(t)
	orig := note{Path: "Draft.md", Content: "v1", Mtime: ago(30 * 24 * time.Hour), Ctime: ago(30 * 24 * time.Hour)}
	mac := s.connect("Mac")
	mac.modify(orig)
	phone := s.connect("Android")
	last := phone.sync(0, []note{orig}, nil).LastTime

	mac.remove("Draft.md")
	s.purgeDeleted()

	edited := note{Path: "Draft.md", Content: "v2 written offline", Mtime: ago(time.Minute), Ctime: orig.Ctime}
	phone = s.connect("Android-reconnected")
	res := phone.sync(last, []note{edited}, nil)
	if got := res.Actions["Draft.md"]; got != "NoteSyncNeedPush" {
		t.Fatalf("server answered %q for a copy edited offline, want NoteSyncNeedPush (all: %v)", got, res.Actions)
	}
}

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

// A copy whose content differs from the purged delete is pushed even when it is older: the
// server no longer has that text, so deleting it on the client could lose it for good.
func TestPurgedDeleteKeepsDifferentOlderCopy(t *testing.T) {
	s := newServer(t)
	mac := s.connect("Mac")
	mac.modify(note{Path: "Plan.md", Content: "v1", Mtime: ago(40 * 24 * time.Hour), Ctime: ago(40 * 24 * time.Hour)})
	phone := s.connect("Android")
	stale := note{Path: "Plan.md", Content: "v1 edited on the phone", Mtime: ago(35 * 24 * time.Hour), Ctime: ago(40 * 24 * time.Hour)}
	last := phone.sync(0, nil, nil).LastTime

	mac.modify(note{Path: "Plan.md", Content: "v2 from the Mac", Mtime: ago(30 * 24 * time.Hour), Ctime: ago(40 * 24 * time.Hour)})
	mac.remove("Plan.md")
	s.purgeDeleted()

	phone = s.connect("Android-reconnected")
	res := phone.sync(last, []note{stale}, nil)
	if got := res.Actions["Plan.md"]; got != "NoteSyncNeedPush" {
		t.Fatalf("server answered %q for a copy whose text the server never had, want NoteSyncNeedPush (all: %v)", got, res.Actions)
	}
}
