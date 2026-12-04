// Added by the bondarev/fast-note-sync-service fork.

package service

// ClientCopyOutlivesDelete reports whether a client's copy of a note is not the version a
// server-side delete removed: its content differs and it was modified after that version.
// Such a copy is a newer note (an offline edit, or a new note at a reused path) and must be
// uploaded; any other copy is the deleted note and the client is told to delete it.
func ClientCopyOutlivesDelete(clientHash string, clientMtime int64, deletedHash string, deletedMtime int64) bool {
	return clientHash != deletedHash && clientMtime > deletedMtime
}
