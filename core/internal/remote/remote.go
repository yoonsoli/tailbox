// Package remote is the client side of the drive server wire protocol
// (docs/DESIGN.md). One HTTP implementation; constructors differ only in how
// they obtain a base URL and credentials (SSH tunnel, tailscale serve, test dir).
package remote

import (
	"context"
	"errors"
	"io"

	"tailbox/internal/tree"
)

type Info struct {
	App     string `json:"app"`
	Version string `json:"version"`
	RootID  string `json:"rootId"`
	Name    string `json:"name"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	User    string `json:"user,omitempty"`
}

type ListEntry struct {
	Name  string    `json:"name"`
	Kind  tree.Kind `json:"t"`
	Size  int64     `json:"s,omitempty"`
	Mtime int64     `json:"m,omitempty"`
}

var (
	// ErrPrecondition: the remote path is not in the state the caller believed (HTTP 409).
	ErrPrecondition = errors.New("remote changed since it was listed")
	// ErrDisconnected: the transport is gone; the caller should reconnect.
	ErrDisconnected = errors.New("disconnected from remote")
	ErrNotFound     = errors.New("not found on remote")
)

// TreeResult is one /tree response. NotModified means the etag still matched and
// Entries/Opaque are nil.
type TreeResult struct {
	ETag        string
	Entries     []tree.Entry
	Opaque      []string
	NotModified bool
}

var ErrNotInitialized = errors.New("remote folder is not initialized (.tailbox/id missing)")

type Remote interface {
	Ping(ctx context.Context) (Info, error)
	// Init creates the remote root id if missing (GET /ping?init=1). Only a new drive calls it.
	Init(ctx context.Context) (Info, error)
	Tree(ctx context.Context, etag string) (TreeResult, error)
	Hash(ctx context.Context, path string) (sha256hex string, err error)
	// Wait long-polls until the remote etag differs from etag (changed=true) or the server times out.
	Wait(ctx context.Context, etag string) (changed bool, err error)
	List(ctx context.Context, dir string) ([]ListEntry, error)
	Download(ctx context.Context, path string, w io.Writer, progress func(n int64)) (tree.Entry, error)
	Upload(ctx context.Context, path string, mtime int64, r io.Reader, size int64, cond string, progress func(n int64)) (tree.Entry, error)
	Mkdir(ctx context.Context, path string) error
	Delete(ctx context.Context, path, cond string) error
	Move(ctx context.Context, from, to, cond string) error
	Close() error
}
