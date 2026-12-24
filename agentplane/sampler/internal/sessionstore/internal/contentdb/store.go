package contentdb

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// Bound database work even for long, image-heavy contexts.
const batchSize = 256

// ContentReferences resolves the children of a stored content row. The payload
// is borrowed and must remain immutable.
type ContentReferences func(content.ContentKind, json.RawMessage) ([]content.ContentID, error)

// Store provides transaction-scoped access to content and immutable context chains.
// The caller owns tx and decides whether the work commits or rolls back.
type Store struct {
	Reader
	pending map[content.ContentID]content.StoredContent
}

// Reader resolves content and validates context chains within one transaction.
type Reader struct {
	ctx        context.Context
	q          *sqlcdb.Queries
	references ContentReferences
	cache      map[content.ContentID]content.StoredContent
	previous   *WorkingSet
	reusedRows int
	retain     bool
	timing     *ReadTiming
	observe    func(ReadTiming)
}

// ReadTiming measures a read operation and time spent on its PostgreSQL reads
// and row validation.
type ReadTiming struct {
	Total, ContextRefs, ContentFetch time.Duration
	// Verification is part of ContentFetch. Count scanned payloads even if
	// verification fails, but never count reads served from cache.
	Verification time.Duration
	Queries      int64
	Rows         int64
	PayloadBytes int64
}

func (s *Reader) SetReadTimingObserver(observe func(ReadTiming)) {
	s.observe = observe
}

// MeasureReads reports the read operation's timing when its returned function
// is called. A Reader measures one operation at a time.
func (s *Reader) MeasureReads() func() {
	if s.observe == nil {
		return func() {}
	}
	started := time.Now()
	var timing ReadTiming
	s.timing = &timing
	return func() {
		timing.Total = time.Since(started)
		s.timing = nil
		s.observe(timing)
	}
}

func accumulateDuration(elapsed *time.Duration, started time.Time) {
	*elapsed += time.Since(started)
}

var _ content.ReadWriter = (*Store)(nil)

func New(ctx context.Context, tx *sql.Tx, references ContentReferences) *Store {
	return &Store{
		Reader:  newReader(ctx, tx, references),
		pending: map[content.ContentID]content.StoredContent{},
	}
}

func newReader(ctx context.Context, tx *sql.Tx, references ContentReferences) Reader {
	return Reader{ctx: ctx, q: sqlcdb.New(tx), references: references, cache: map[content.ContentID]content.StoredContent{}}
}

func (s *Store) PutContent(kind content.ContentKind, payload json.RawMessage) (content.ContentID, error) {
	stored, err := content.CanonicalContent(kind, payload)
	if err != nil {
		return "", err
	}
	s.cache[stored.ID] = stored
	s.pending[stored.ID] = stored
	return stored.ID, nil
}

func (s *Reader) GetContent(id content.ContentID) (content.StoredContent, error) {
	stored, err := s.getContent(id)
	if s.retain {
		stored.Payload = bytes.Clone(stored.Payload)
	}
	return stored, err
}

func (s *Reader) getContent(id content.ContentID) (content.StoredContent, error) {
	if stored, ok := s.lookupContent(id); ok {
		return stored, nil
	}
	if s.timing != nil {
		s.timing.Queries++
		defer accumulateDuration(&s.timing.ContentFetch, time.Now())
	}
	row, err := s.q.GetContent(s.ctx, string(id))
	stored := content.StoredContent{ID: id, Kind: content.ContentKind(row.Kind), Payload: row.Payload}
	if err != nil {
		return stored, err
	}
	if err := s.cacheVerified(stored); err != nil {
		return stored, err
	}
	return stored, nil
}

func (s *Reader) cacheVerified(stored content.StoredContent) error {
	var started time.Time
	if s.timing != nil {
		started = time.Now()
		s.timing.Rows++
		s.timing.PayloadBytes += int64(len(stored.Payload))
	}
	err := content.VerifyContent(stored)
	if s.timing != nil {
		accumulateDuration(&s.timing.Verification, started)
	}
	if err != nil {
		return err
	}
	s.cache[stored.ID] = stored
	return nil
}

// Prefetch resolves each breadth in batches so reading a long context does not
// make a database roundtrip per block.
func (s *Reader) Prefetch(ids []content.ContentID) error {
	seen := map[content.ContentID]bool{}
	for len(ids) > 0 {
		level := make([]content.ContentID, 0, len(ids))
		var missing []content.ContentID
		for _, id := range ids {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			level = append(level, id)
			if _, ok := s.lookupContent(id); !ok {
				missing = append(missing, id)
			}
		}
		for batch := range slices.Chunk(missing, batchSize) {
			if err := s.fetchBatch(batch); err != nil {
				return err
			}
		}
		ids = nil
		for _, id := range level {
			stored, ok := s.cache[id]
			if !ok {
				return fmt.Errorf("missing provider content %s", id)
			}
			refs, err := s.references(stored.Kind, stored.Payload)
			if err != nil {
				return err
			}
			ids = append(ids, refs...)
		}
	}
	return nil
}

func (s *Reader) fetchBatch(ids []content.ContentID) error {
	if s.timing != nil {
		s.timing.Queries++
		defer accumulateDuration(&s.timing.ContentFetch, time.Now())
	}
	rows, err := s.q.ContentBatch(s.ctx, contentIDs(ids))
	if err != nil {
		return err
	}
	for _, row := range rows {
		stored := content.StoredContent{ID: content.ContentID(row.ID), Kind: content.ContentKind(row.Kind), Payload: row.Payload}
		if err := s.cacheVerified(stored); err != nil {
			return err
		}
	}
	return nil
}

func contentIDs(ids []content.ContentID) []string {
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = string(id)
	}
	return keys
}

// Look up IDs first to avoid resending large payloads already stored.
func (s *Store) existingContent(ids []content.ContentID) (map[content.ContentID]bool, error) {
	rows, err := s.q.ExistingContent(s.ctx, contentIDs(ids))
	if err != nil {
		return nil, err
	}
	known := map[content.ContentID]bool{}
	for _, id := range rows {
		known[content.ContentID(id)] = true
	}
	return known, nil
}

func (s *Store) Save() error {
	ids := slices.Sorted(maps.Keys(s.pending))
	for batch := range slices.Chunk(ids, batchSize) {
		known, err := s.existingContent(batch)
		if err != nil {
			return err
		}
		keys := make([]string, 0, len(batch))
		kinds := make([]string, 0, len(batch))
		payloads := make([][]byte, 0, len(batch))
		for _, id := range batch {
			if known[id] {
				continue
			}
			stored := s.pending[id]
			keys = append(keys, string(id))
			kinds = append(kinds, string(stored.Kind))
			payloads = append(payloads, stored.Payload)
		}
		if len(keys) == 0 {
			continue
		}
		if err := s.q.InsertContent(s.ctx, keys, kinds, payloads); err != nil {
			return err
		}
	}
	clear(s.pending)
	return nil
}

type contextItem struct {
	API     protocol.APIStyle `json:"api"`
	Parent  string            `json:"parent"`
	Content content.ContentID `json:"content"`
}

func contextItemID(item contextItem) string {
	// This is a fixed sampler context record, encoded by the standard JSON codec.
	wire, _ := json.Marshal(item)
	sum := sha256.Sum256(append([]byte("agentplane/provider-context/v1\x00"), wire...))
	return hex.EncodeToString(sum[:])
}

// chain[0] is the existing root. Each following ID hashes its predecessor
// and the next content reference, so adjacent slices supply parents and keys.
func contextChain(api protocol.APIStyle, root string, contents []content.ContentID) []string {
	chain := make([]string, len(contents)+1)
	chain[0] = root
	for i, id := range contents {
		chain[i+1] = contextItemID(contextItem{API: api, Parent: chain[i], Content: id})
	}
	return chain
}

func (s *Store) insertContext(api protocol.APIStyle, prefixCount int, chain []string, suffix []content.ContentID) (string, error) {
	for batch := range slices.Chunk(suffix, batchSize) {
		n := len(batch)
		if err := s.q.InsertContextItems(s.ctx, sqlcdb.InsertContextItemsParams{
			Api: string(api), PrefixCount: int64(prefixCount), Ids: chain[1 : n+1], Parents: chain[:n], Contents: contentIDs(batch),
		}); err != nil {
			return "", err
		}
		chain = chain[n:]
		prefixCount += n
	}
	return chain[0], nil
}

func (s *Store) StoreContext(api protocol.APIStyle, contents []content.ContentID) (string, error) {
	if api != protocol.APIStyleResponses && api != protocol.APIStyleAnthropicMessages && api != protocol.APIStyleChatCompletions {
		return "", protocol.ErrInvalid
	}
	if err := s.Save(); err != nil {
		return "", err
	}
	if len(contents) == 0 {
		return "", nil
	}
	chain := contextChain(api, "", contents)
	root := chain[len(contents)]
	// Most writes leave the context unchanged. Check only the root in that case.
	exists, err := s.q.ContextExists(s.ctx, root)
	if err != nil {
		return "", err
	}
	if exists {
		return root, nil
	}
	// Each immutable row references its parent, so the last match implies
	// every earlier row exists. Only the remaining suffix needs inserting.
	stored, err := s.q.StoredContextPrefix(s.ctx, chain[1:])
	if err != nil {
		return "", err
	}
	prefix := int(stored)
	return s.insertContext(api, prefix, chain[prefix:], contents[prefix:])
}

// AppendContextIDs stores only newly appended records, sharing the immutable prefix.
func (s *Store) AppendContextIDs(api protocol.APIStyle, root string, prefixCount int, suffix []content.ContentID) (string, error) {
	if prefixCount > 0 && root == "" {
		return "", errors.New("nonempty provider context prefix has no root")
	}
	if prefixCount == 0 && root != "" {
		return "", errors.New("empty provider context prefix has a root")
	}
	if err := s.Save(); err != nil {
		return "", err
	}
	return s.insertContext(api, prefixCount, contextChain(api, root, suffix), suffix)
}

func (s *Reader) LoadContext(id string) ([]content.ContentID, error) {
	if id == "" {
		return nil, nil
	}
	if s.timing != nil {
		defer accumulateDuration(&s.timing.ContextRefs, time.Now())
	}
	rows, err := s.q.ContextChain(s.ctx, id)
	if err != nil {
		return nil, err
	}
	return verifyContext(rows, id, "", 0)
}

// LoadTranscriptAfter reads the original occurrences up to a captured head.
// Include the boundary node for validation, but never fetch its payload.
func (s *Reader) LoadTranscriptAfter(conversationID string, api protocol.APIStyle, id, boundary string, boundaryCount int) ([]content.ContentID, error) {
	if boundaryCount < 0 || (boundary == "") != (boundaryCount == 0) || (id == "" && boundary != "") {
		return nil, fmt.Errorf("invalid provider context boundary %s", boundary)
	}
	if id == "" {
		return nil, nil
	}
	if s.timing != nil {
		defer accumulateDuration(&s.timing.ContextRefs, time.Now())
	}
	rows, err := s.q.TranscriptContextAfter(s.ctx, sqlcdb.TranscriptContextAfterParams{
		BoundaryCount: int64(boundaryCount), ConversationID: conversationID, Api: string(api), Head: id,
	})
	if err != nil {
		return nil, err
	}
	chain := make([]sqlcdb.ContextChainRow, len(rows))
	for i, row := range rows {
		chain[i] = sqlcdb.ContextChainRow(row)
	}
	return verifyContext(chain, id, boundary, boundaryCount)
}

func verifyContext(rows []sqlcdb.ContextChainRow, id, boundary string, boundaryCount int) ([]content.ContentID, error) {
	var ids []content.ContentID
	previous := ""
	for _, row := range rows {
		key := row.ID
		item := contextItem{API: protocol.APIStyle(row.Api), Parent: row.ParentID, Content: content.ContentID(row.ContentID)}
		count, parentCount := int(row.ItemCount), int(row.ParentCount)
		if contextItemID(item) != key {
			return nil, fmt.Errorf("invalid provider context %s", key)
		}
		if boundary != "" && previous == "" {
			if key != boundary || count != boundaryCount || count != parentCount+1 || (item.Parent != "" && parentCount == 0) {
				return nil, fmt.Errorf("invalid provider context boundary %s", boundary)
			}
			previous = key
			continue
		}
		expectedCount := boundaryCount + len(ids) + 1
		if count != expectedCount || item.Parent != previous {
			return nil, fmt.Errorf("invalid provider context %s", key)
		}
		previous = key
		ids = append(ids, item.Content)
	}
	if previous != id {
		return nil, fmt.Errorf("missing provider context %s", id)
	}
	return ids, nil
}

// TranscriptRecord resolves a one-based occurrence for inspection under the
// conversation lock. Verify its hash and link without loading other payloads.
func (s *Reader) TranscriptRecord(conversationID string, api protocol.APIStyle, sequence int) (content.ContentID, error) {
	row, err := s.q.TranscriptRecord(s.ctx, conversationID, int64(sequence))
	key, previous := row.ID, row.PreviousID
	item := contextItem{API: protocol.APIStyle(row.Api), Parent: row.ParentID, Content: content.ContentID(row.ContentID)}
	if errors.Is(err, sql.ErrNoRows) {
		return "", protocol.ErrMissing
	}
	if err != nil {
		return "", err
	}
	if item.API != api || contextItemID(item) != key || item.Parent != previous || (sequence > 1 && previous == "") {
		return "", fmt.Errorf("invalid transcript record %d: %w", sequence, protocol.ErrInvalid)
	}
	return item.Content, nil
}

func (s *Reader) ContextExtends(current, base string) (bool, error) {
	if current == base {
		return true, nil
	}
	if current == "" {
		return false, nil
	}
	return s.q.ContextExtends(s.ctx, base, current)
}

func (s *Reader) ContextItemCount(id string) (int, error) {
	count, err := s.q.ContextItemCount(s.ctx, id)
	return int(count), err
}

// ValidatedContextItemCount checks the immutable head and its link to its
// parent before an append that shares a previously inspected prefix.
func (s *Reader) ValidatedContextItemCount(api protocol.APIStyle, id string) (int, error) {
	row, err := s.q.ContextHead(s.ctx, id)
	if err != nil {
		return 0, err
	}
	item := contextItem{API: protocol.APIStyle(row.Api), Parent: row.ParentID, Content: content.ContentID(row.ContentID)}
	count, parentCount := int(row.ItemCount), int(row.ParentCount)
	if item.API != api || contextItemID(item) != id || count != parentCount+1 || (item.Parent != "" && parentCount == 0) {
		return 0, fmt.Errorf("invalid provider context %s", id)
	}
	return count, nil
}
