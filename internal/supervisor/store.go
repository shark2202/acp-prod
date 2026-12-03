package supervisor

import (
	"context"
	"sync"
	"time"

	"acpprod/internal/ports"
)

// Session is the supervisor's durable session record. In v1 it stands in for
// the agent_session row; keeping it in a separate Store that can be shared
// across Supervisor instances models a node restart with the DB intact.
type Session struct {
	ID                      string
	WorkspaceID             string
	EnvironmentID           string
	AgentKey                string
	Mode                    string
	Workdir                 string
	PermissionPolicy        string
	AcpSessionID            string
	Status                  string
	WaitReason              string
	Usage                   ports.Usage
	SupervisionEnabled      bool
	CompletedAt             *time.Time
	CompletionPendingTurnID string
	Closed                  bool
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

func (s *Session) clone() *Session {
	cp := *s
	if s.CompletedAt != nil {
		t := *s.CompletedAt
		cp.CompletedAt = &t
	}
	return &cp
}

// Store is a concurrency-safe in-memory session registry. It satisfies the
// turn queue's Gate interface structurally (SessionState), so neither module
// imports the other.
type Store struct {
	mu       sync.Mutex
	sessions map[string]*Session
}

// NewStore builds an empty store.
func NewStore() *Store {
	return &Store{sessions: make(map[string]*Session)}
}

// Put inserts or replaces a session (stores a copy).
func (s *Store) Put(rec *Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[rec.ID] = rec.clone()
}

// Get returns a copy of the session and whether it existed.
func (s *Store) Get(id string) (*Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.sessions[id]
	if !ok {
		return nil, false
	}
	return rec.clone(), true
}

// List returns copies of every session record, in unspecified order. The
// copies are detached: mutating them never changes the store. Callers that need
// an ordering (e.g. the reclaim janitor's LRU pass) sort the result themselves.
func (s *Store) List() []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Session, 0, len(s.sessions))
	for _, rec := range s.sessions {
		out = append(out, rec.clone())
	}
	return out
}

// Update mutates a session under lock; returns false if it does not exist.
func (s *Store) Update(id string, fn func(*Session)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.sessions[id]
	if !ok {
		return false
	}
	fn(rec)
	return true
}

// Close marks a session closed.
func (s *Store) Close(id string) bool {
	return s.Update(id, func(rec *Session) {
		rec.Closed = true
		rec.Status = "closed"
	})
}

// SessionState implements the turn queue Gate: (exists, closed, error).
func (s *Store) SessionState(_ context.Context, id string) (bool, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.sessions[id]
	if !ok {
		return false, false, nil
	}
	return true, rec.Closed, nil
}
