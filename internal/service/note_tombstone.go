// Added by the bondarev/fast-note-sync-service fork.

package service

import (
	"context"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
)

// PurgedDeletes returns, for the given path hashes, the tombstones of deletes whose records
// were purged and whose path holds no note record now.
func (s *noteService) PurgedDeletes(ctx context.Context, uid int64, vault string, pathHashes []string) (map[string]*domain.NoteTombstone, error) {
	if len(pathHashes) == 0 {
		return map[string]*domain.NoteTombstone{}, nil
	}
	vaultID, err := s.vaultService.MustGetID(ctx, uid, vault)
	if err != nil {
		return nil, err
	}
	tombstones, err := s.noteRepo.ListTombstones(ctx, pathHashes, vaultID, uid)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	if len(tombstones) == 0 {
		return tombstones, nil
	}
	hits := make([]string, 0, len(tombstones))
	for ph := range tombstones {
		hits = append(hits, ph)
	}
	// A record at the path means the note was created again after the purge.
	rows, err := s.noteRepo.ListByPathHashesMeta(ctx, hits, vaultID, uid)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	for ph := range rows {
		delete(tombstones, ph)
	}
	return tombstones, nil
}
