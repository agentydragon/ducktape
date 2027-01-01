// Package native owns execution sessions and their local processes.
package native

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

var (
	ErrUnknownSession  = errors.New("session not found")
	ErrForeignSession  = errors.New("execution session belongs to a different caller")
	ErrSessionAttached = errors.New("session already attached")
	ErrUnknownProcess  = errors.New("process not found")
	ErrProcessExists   = errors.New("process ID already exists")
	ErrInvalidRequest  = errors.New("invalid request")
	ErrStartRefused    = errors.New("no process started")
	ErrUnknownFile     = errors.New("file handle not found")
)

type FileMetadata struct {
	IsDirectory bool
	IsFile      bool
	IsSymlink   bool
	Size        uint64
}

type Server struct {
	lifetime       uuid.UUID
	owned          *Session // Private process table, never published as an attachable execution session.
	mu             sync.Mutex
	limits         *envconfig.NativeExecutionLimits
	sessions       map[string]*Session
	closed         bool
	outputBytes    atomic.Int64
	processCount   atomic.Int64
	writeCount     atomic.Int64
	stdinBytes     atomic.Int64
	fatal          chan error
	fatalOnce      sync.Once
	waitChild      func(int, *childSiginfo) error
	launcher       CommandLauncher
	commandStartup time.Duration
	commandFence   time.Duration
}

// Attribution identifies the caller within this backend lifetime. The local
// Codex transport has neither a sampler Session nor a delegated Identity.
type Attribution struct {
	SessionID   string
	IdentityUID string
}

type Session struct {
	owner            Attribution
	id               string
	server           *Server
	mu               sync.Mutex
	changeMu         sync.Mutex
	changed          chan struct{}
	processes        map[string]*process
	files            map[string]*os.File
	closed           bool
	attachments      int
	expiry           *time.Timer
	expiryGeneration uint64
	// starting reserves process IDs whose Start is launching without mu held.
	starting map[string]struct{}
	// starts counts in-flight Starts; close waits for them so it also cleans up what they publish.
	starts sync.WaitGroup
}

// NewWithLimits validates limits before using them for new sessions.
func NewWithLimits(limits *envconfig.NativeExecutionLimits) (*Server, error) {
	if limits == nil {
		return nil, errors.New("native execution limits are required")
	}
	if err := protosettings.Validate(limits); err != nil {
		return nil, err
	}
	resolved := proto.CloneOf(limits)
	if resolved.ProcessService == nil {
		resolved.ProcessService = resolved.UnaryProcesses
		resolved.UnaryProcesses = nil
	}
	return newServer(resolved), nil
}

// NewWithLauncher uses an external owner for command placement. A nil launcher
// retains the existing direct-child behavior.
func NewWithLauncher(limits *envconfig.NativeExecutionLimits, launcher CommandLauncher, startup, fence time.Duration) (*Server, error) {
	s, err := NewWithLimits(limits)
	if err != nil {
		return nil, err
	}
	if startup <= 0 || fence <= 0 {
		return nil, errors.New("managed command timeouts must be positive")
	}
	s.commandStartup, s.commandFence = startup, fence
	s.launcher = launcher
	return s, nil
}

// EnvironmentPolicy is a copy of the executor policy for Session launches.
func (s *Server) EnvironmentPolicy() *envconfig.NativeEnvironmentPolicy {
	return proto.CloneOf(s.limits.GetEnvironmentPolicy())
}

func newServer(limits *envconfig.NativeExecutionLimits) *Server {
	s := &Server{lifetime: uuid.New(), limits: limits, sessions: make(map[string]*Session), fatal: make(chan error, 1), waitChild: waitChild}
	s.owned = &Session{server: s, processes: make(map[string]*process), starting: make(map[string]struct{}), changed: make(chan struct{})}
	return s
}

func (r *Processes) Limits() *envconfig.ProcessServiceLimits {
	return proto.CloneOf(r.table.server.limits.GetProcessService())
}

// Fatal reports lost ownership of a child. The embedding owner must fence the
// whole process domain rather than continuing to accept work.
func (s *Server) Fatal() <-chan error { return s.fatal }
func (s *Server) fail(err error)      { s.fatalOnce.Do(func() { s.fatal <- err }) }

func (s *Server) OpenSession(resume string) (*Session, error) {
	return s.openSession(Attribution{}, resume)
}

func (s *Server) OpenAttributedSession(owner Attribution, resume string) (*Session, error) {
	if (owner.SessionID == "") == (owner.IdentityUID == "") {
		return nil, fmt.Errorf("%w: exactly one attribution required", ErrInvalidRequest)
	}
	return s.openSession(owner, resume)
}

func (s *Server) openSession(owner Attribution, resume string) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("server closed")
	}
	if resume != "" {
		session, ok := s.sessions[resume]
		if !ok {
			return nil, ErrUnknownSession
		}
		if session.owner != owner {
			if owner == (Attribution{}) {
				return nil, ErrUnknownSession
			}
			return nil, ErrForeignSession
		}
		if session.attachments != 0 {
			return nil, ErrSessionAttached
		}
		if session.expiry != nil {
			session.expiry.Stop()
			session.expiry = nil
		}
		session.attachments++
		return session, nil
	}
	if len(s.sessions) >= int(s.limits.GetMaxSessions()) {
		return nil, errors.New("session limit reached")
	}
	idb := make([]byte, 16)
	if _, err := rand.Read(idb); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(idb)
	session := &Session{owner: owner, id: id, server: s, processes: make(map[string]*process), starting: make(map[string]struct{}), files: make(map[string]*os.File), attachments: 1, changed: make(chan struct{})}
	s.sessions[id] = session
	return session, nil
}

// Detach preserves a disconnected session for the configured retention period.
// Each successful OpenSession must have a matching Detach.
func (s *Server) Detach(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.sessions[id]
	if session == nil || session.attachments == 0 {
		return
	}
	session.attachments--
	if session.attachments != 0 {
		return
	}
	session.expiryGeneration++
	generation := session.expiryGeneration
	session.expiry = time.AfterFunc(s.limits.GetSessionRetention().AsDuration(), func() { s.expire(id, session, generation) })
}

func (s *Server) expire(id string, session *Session, generation uint64) {
	s.mu.Lock()
	if s.sessions[id] != session || session.attachments != 0 || session.expiryGeneration != generation {
		s.mu.Unlock()
		return
	}
	delete(s.sessions, id)
	s.mu.Unlock()
	session.close()
}

func (s *Server) Session(owner Attribution, id string) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("server closed")
	}
	session := s.sessions[id]
	if session == nil {
		return nil, ErrUnknownSession
	}
	if session.owner != owner {
		return nil, ErrForeignSession
	}
	return session, nil
}

// RemoveSession closes a session and its resources. Callers must ensure no active attachment.
func (s *Server) RemoveSession(id string) error {
	s.mu.Lock()
	session := s.sessions[id]
	if session == nil {
		s.mu.Unlock()
		return ErrUnknownSession
	}
	if session.attachments != 0 {
		s.mu.Unlock()
		return errors.New("session has active attachments")
	}
	if session.expiry != nil {
		session.expiry.Stop()
	}
	delete(s.sessions, id)
	s.mu.Unlock()
	session.close()
	return nil
}

func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	sessions := make([]*Session, 0, len(s.sessions))
	sessions = append(sessions, s.owned)
	for _, session := range s.sessions {
		if session.expiry != nil {
			session.expiry.Stop()
		}
		sessions = append(sessions, session)
	}
	s.sessions = make(map[string]*Session)
	s.mu.Unlock()
	for _, session := range sessions {
		session.close()
	}
	return nil
}

// ProcessIDs lists processes retained by this session.
func (s *Session) ProcessIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.processes))
	for id := range s.processes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
func (s *Session) ID() string { return s.id }

// Changes returns a channel closed at the next process state or output change.
// Subscribe before inspecting state to avoid missing a concurrent change.
func (s *Session) Changes() <-chan struct{} {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	return s.changed
}

func (s *Session) signalChange() {
	s.changeMu.Lock()
	close(s.changed)
	s.changed = make(chan struct{})
	s.changeMu.Unlock()
}

func (s *Session) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	s.starts.Wait()
	s.mu.Lock()
	ps := make([]*process, 0, len(s.processes))
	for _, p := range s.processes {
		ps = append(ps, p)
	}
	fs := make([]*os.File, 0, len(s.files))
	for _, f := range s.files {
		fs = append(fs, f)
	}
	s.files = make(map[string]*os.File)
	s.mu.Unlock()
	for _, p := range ps {
		p.mu.Lock()
		p.outputDisabled = true
		p.stopIdleLocked()
		p.server.outputBytes.Add(-int64(p.bytes))
		p.bytes = 0
		p.chunks = nil
		for _, reader := range p.readers {
			_ = reader.Close()
		}
		p.requestReapLocked()
		p.mu.Unlock()
		p.disposeWrites()
	}
	for _, f := range fs {
		_ = f.Close()
	}
}

func filePath(value string) (string, error) {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") || !filepath.IsAbs(u.Path) || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%w: expected absolute file URI", ErrInvalidRequest)
	}
	return u.Path, nil
}

func (s *Session) Metadata(path string) (FileMetadata, error) {
	path, err := filePath(path)
	if err != nil {
		return FileMetadata{}, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return FileMetadata{}, err
	}
	return FileMetadata{IsDirectory: info.IsDir(), IsFile: info.Mode().IsRegular(), IsSymlink: info.Mode()&os.ModeSymlink != 0, Size: uint64(info.Size())}, nil
}

func (s *Session) OpenFile(id, path string) error {
	if id == "" {
		return errors.New("file handle required")
	}
	path, err := filePath(path)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("session closed")
	}
	if len(s.files) >= int(s.server.limits.GetMaxFilesPerSession()) {
		return errors.New("file handle limit reached")
	}
	if s.files[id] != nil {
		return errors.New("file handle exists")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	s.files[id] = f
	return nil
}

func (s *Session) ReadFile(id string, offset int64, length int) ([]byte, bool, error) {
	if offset < 0 || length < 0 || length > int(s.server.limits.GetMaxReadBytes()) {
		return nil, false, fmt.Errorf("%w: invalid file range", ErrInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[id]
	if f == nil {
		return nil, false, ErrUnknownFile
	}
	b := make([]byte, length)
	n, err := f.ReadAt(b, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	return b[:n], errors.Is(err, io.EOF), nil
}

func (s *Session) CloseFile(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[id]
	if f == nil {
		return ErrUnknownFile
	}
	// The handle is gone even if closing its descriptor fails.
	delete(s.files, id)
	return f.Close()
}
