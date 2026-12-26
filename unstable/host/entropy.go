//go:build !bge_test

package host

import (
	"crypto/rand"

	"bge.invalid/engine/unstable/storage"
)

type hooks struct{}
type matchHooks struct{}

func (matchHooks) due(seq int64) bool  { return seq%32 == 0 }
func (matchHooks) canCheckpoint() bool { return true }

func (m *match) openJournal(scratch *frontier) (*storage.Store, error) {
	return storage.Open(m.dir, m.id, m.recovery(scratch))
}

func (s *Server) seed() (seed [32]byte) {
	rand.Read(seed[:])
	return seed
}
