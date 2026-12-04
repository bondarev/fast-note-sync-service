// Added by the bondarev/fast-note-sync-service fork.

package model

const TableNameNoteTombstone = "note_tombstone"

// NoteTombstone remembers a deleted note after its record is purged by soft-delete retention,
// so a device that was offline longer than the retention period still learns about the delete.
type NoteTombstone struct {
	ID          int64  `gorm:"column:id;primaryKey;autoIncrement" json:"id"`
	VaultID     int64  `gorm:"column:vault_id;uniqueIndex:idx_note_tombstone_vault_path,priority:1;not null" json:"vaultId"`
	PathHash    string `gorm:"column:path_hash;type:varchar(255);uniqueIndex:idx_note_tombstone_vault_path,priority:2;not null" json:"pathHash"`
	Path        string `gorm:"column:path;type:text;default:''" json:"path"`
	ContentHash string `gorm:"column:content_hash;type:varchar(255);default:''" json:"contentHash"`
	Mtime       int64  `gorm:"column:mtime;default:0" json:"mtime"`
	DeletedAt   int64  `gorm:"column:deleted_at;default:0" json:"deletedAt"` // updated_timestamp of the purged delete record
}

func (*NoteTombstone) TableName() string {
	return TableNameNoteTombstone
}
