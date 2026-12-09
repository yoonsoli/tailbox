// Package syncer keeps one local folder in two-way sync with one Remote
// (docs/DESIGN.md "Sync algorithm"). Plan is pure; Syncer executes plans.
package syncer

import (
	"context"
	"time"

	"tailbox/internal/remote"
)

type State string

const (
	Connecting     State = "connecting"
	Syncing        State = "syncing"
	Idle           State = "idle"
	Paused         State = "paused"
	Error          State = "error"
	NeedsAttention State = "needs_attention"
)

type Transfer struct {
	Path  string `json:"path"`
	Dir   string `json:"dir"` // "up" | "down"
	Done  int64  `json:"done"`
	Total int64  `json:"total"`
}

type PendingDeletes struct {
	Side  string `json:"side"` // "local" | "remote": the side whose files would be deleted
	Count int    `json:"count"`
}

type Rate struct {
	Up   float64 `json:"up"`   // bytes/s, smoothed
	Down float64 `json:"down"` // bytes/s, smoothed
}

type Failure struct {
	Path    string    `json:"path"`
	Error   string    `json:"error"`
	RetryAt time.Time `json:"retryAt"`
}

// Attention explains a NeedsAttention state. Kind is one of
// "deletes", "local_changed", "remote_changed", "not_initialized".
type Attention struct {
	Kind    string `json:"kind"`
	Message string `json:"message"` // plain Korean
}

// Status is the per-drive part of the engine's GET /api/status (DESIGN.md).
type Status struct {
	State          State           `json:"state"`
	Message        string          `json:"message"`
	LastSync       *time.Time      `json:"lastSync"`
	Files          int             `json:"files"`
	Bytes          int64           `json:"bytes"`
	Queue          int             `json:"queue"`
	Rate           Rate            `json:"rate"`
	Transfers      []Transfer      `json:"transfers"`
	PendingDeletes *PendingDeletes `json:"pendingDeletes"`
	Conflicts      []string        `json:"conflicts"`
	Attention      *Attention      `json:"attention"`
	Failures       []Failure       `json:"failures"`
	Skipped        []string        `json:"skipped"` // opaque paths worth telling the user about (collisions, symlinks), first 20
}

type Config struct {
	Local     string // absolute local root
	StatePath string // where the Base is persisted (JSON)
	Hostname  string // used in conflict copy names
	// LocalRescan is how often the local tree is rescanned without a Kick (engine 10s, CLI 3s).
	LocalRescan time.Duration
	// Connect (re)establishes the remote. Called on start and after ErrDisconnected, with backoff.
	Connect func(ctx context.Context) (remote.Remote, error)
	Log     func(level, msg string)
	// AutoConfirmDeletes skips the mass-delete guard (CLI --yes).
	AutoConfirmDeletes bool
}

// New returns a Syncer; nothing runs until Run.
func New(cfg Config) *Syncer { return newSyncer(cfg) }

// Run loops until ctx is done: connect, cycle, wait for Kick / remote Wait / timers.
func (s *Syncer) Run(ctx context.Context) { s.run(ctx) }

// Kick requests a cycle soon (FSEvents, "sync now").
func (s *Syncer) Kick() { s.kick() }

func (s *Syncer) SetPaused(p bool) { s.setPaused(p) }

// ConfirmDeletes resolves a NeedsAttention mass-delete hold. accept=false restores the files.
func (s *Syncer) ConfirmDeletes(accept bool) { s.confirmDeletes(accept) }

func (s *Syncer) Status() Status { return s.status() }

// Reset discards the base after an identity mismatch ("새로 합치기") and runs a first sync.
func (s *Syncer) Reset() { s.reset() }

// TrashDir is the local folder where sync-deleted and replaced files go.
func (s *Syncer) TrashDir() string { return s.trashDir() }

// Once runs a single full cycle (CLI --once, tests). It returns the cycle's error.
func (s *Syncer) Once(ctx context.Context) error { return s.once(ctx) }
