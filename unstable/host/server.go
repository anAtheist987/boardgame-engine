// Package host owns the lifetime of the local authority. Only a trusted
// operator can provision a seat. The protocol has no operation for doing so.
package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/plugin"
	"bge.invalid/engine/unstable/transport"
)

var ErrStore = errors.New("store unavailable")

type Config struct {
	Dir      string
	Endpoint string
	// Optional operator-selected installation root, never a client workdir.
	CatalogRoot string
	Factories   []exec.Factory
	Books       []string // additional IDs eligible for lazy offline lookup
}

// GameConfig resolves a composer's games only when starting a host.
func GameConfig(games ...plugin.Game) (Config, error) {
	factories, books, err := plugin.Resolve(installedRoot(), games...)
	if err != nil {
		return Config{}, ErrRegistration
	}
	return Config{Factories: factories, Books: books}, nil
}

type Server struct {
	dir               string
	lock              *os.File
	done              chan struct{}
	closeOnce         sync.Once
	closeErr          error
	copilotWrites     atomic.Bool
	settlementDefects atomic.Uint64

	mu       sync.Mutex
	matches  map[string]*match
	active   sync.WaitGroup
	registry registry
	hooks    hooks
}

// Open waits for exclusive ownership. A competing start cannot open private
// journals, dispatch requests or publish a new endpoint during recovery.
func Open(ctx context.Context, dir string, factories ...exec.Factory) (*Server, error) {
	return OpenConfig(ctx, Config{Dir: dir, Factories: factories})
}

// OpenConfig also admits the composer's books for provisioned seat servers.
func OpenConfig(ctx context.Context, cfg Config) (*Server, error) {
	dir := cfg.Dir
	if dir == "" {
		return nil, ErrStore
	}
	root := cfg.CatalogRoot
	if root == "" {
		root = installedRoot()
	} else if !filepath.IsAbs(root) {
		return nil, ErrStore
	}
	dir, err := filepath.Abs(dir)
	if err != nil || os.MkdirAll(dir, 0700) != nil {
		return nil, ErrStore
	}
	path := filepath.Join(dir, "serve.lock")
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f, err := tryLock(path)
		if err != nil {
			return nil, ErrStore
		}
		if f != nil {
			s := &Server{dir: dir, lock: f, done: make(chan struct{}), matches: make(map[string]*match),
				registry: registry{root: root, books: slices.Clone(cfg.Books), games: make(map[string]exec.Factory)}}
			for _, factory := range cfg.Factories {
				if err := s.Register(factory); err != nil {
					s.Close()
					return nil, err
				}
			}
			return s, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// enter pairs with active.Done. Close signals parked waiters before draining.
func (s *Server) enter() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.done:
		return false
	default:
		s.active.Add(1)
		return true
	}
}

func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		close(s.done)
		s.mu.Unlock()
		s.active.Wait()
		for _, m := range s.matches {
			if m.close() != nil {
				s.closeErr = ErrStore
			}
		}
		if s.lock.Close() != nil {
			s.closeErr = ErrStore
		}
	})
	return s.closeErr
}

// Serve runs an unprovisioned process. Seat listeners are separately bound
// by the operator and cannot choose a role on this endpoint.
func Serve(ctx context.Context, cfg Config) (err error) {
	if cfg.Endpoint == "" {
		return transport.ErrBinding
	}
	s, err := OpenConfig(ctx, cfg)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer func() {
		if closeErr := s.Close(); err == nil {
			err = closeErr
		}
	}()
	ln, err := transport.Listen(cfg.Endpoint)
	if err != nil {
		return err
	}
	return transport.Serve(ctx, ln, s.Public)
}

// Public never opens a match or authorizes a seat command.
func (s *Server) Public(_ context.Context, r wire.Request) wire.Response {
	if (r.Cmd != "doctor" && r.Cmd != "rule") || !s.enter() {
		return wire.Failure("NOT_YOURS")
	}
	defer s.active.Done()
	return s.catalog(r, nil)
}
