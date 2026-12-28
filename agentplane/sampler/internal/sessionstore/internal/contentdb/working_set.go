package contentdb

import (
	"context"
	"database/sql"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
)

const (
	// Allow for the map's slots, headers, growth slack and entry allocations.
	workingSetBytes = 256
	entryBytes      = 192
)

// WorkingSet is an immutable set of verified rows from one provider render.
type WorkingSet struct {
	rows map[content.ContentID]content.StoredContent
}

// NewCachedReader borrows verified rows for a read-only provider render.
func NewCachedReader(ctx context.Context, tx *sql.Tx, references ContentReferences, previous *WorkingSet) *Reader {
	reader := newReader(ctx, tx, references)
	reader.previous = previous
	reader.retain = true
	return &reader
}

func (s *Reader) lookupContent(id content.ContentID) (content.StoredContent, bool) {
	stored, ok := s.cache[id]
	if !ok && s.previous != nil {
		stored, ok = s.previous.rows[id]
		if ok {
			s.cache[stored.ID] = stored
			s.reusedRows++
		}
	}
	return stored, ok
}

// WorkingSetReads counts unique verified rows used by one cache-eligible render.
type WorkingSetReads struct {
	Reused, Fetched int
	HadPrevious     bool
}

// TakeWorkingSet transfers the rows used by this render if they fit together.
// The counts include oversized renders that cannot retain a set. Call only
// after a successful read and dispatch fence, then discard the reader.
func (s *Reader) TakeWorkingSet(maxWorkingSetBytes, maxWorkingSetEntries int) (*WorkingSet, WorkingSetReads) {
	if !s.retain {
		return nil, WorkingSetReads{}
	}
	reads := WorkingSetReads{
		Reused:      s.reusedRows,
		Fetched:     len(s.cache) - s.reusedRows,
		HadPrevious: s.previous != nil,
	}
	if maxWorkingSetBytes < workingSetBytes || len(s.cache) > maxWorkingSetEntries {
		return nil, reads
	}
	remaining := maxWorkingSetBytes - workingSetBytes
	for _, row := range s.cache {
		remaining -= entryBytes + len(row.ID) + len(row.Kind) + cap(row.Payload)
		if remaining < 0 {
			return nil, reads
		}
	}
	set := &WorkingSet{rows: s.cache}
	s.cache = nil
	return set, reads
}
