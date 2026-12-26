//go:build !bge_test

package storage

// These calls compile away. No production selector or report fields.
type cacheObserver struct{}

func (cacheObserver) begin()                  {}
func (cacheObserver) opened()                 {}
func (cacheObserver) closed(string)           {}
func (cacheObserver) disabled() bool          { return false }
func (cacheObserver) expectedVersion() string { return prefixVersion }
func (cacheObserver) wrongPin() bool          { return false }
func (cacheObserver) reused(int64, int64)     {}
func (cacheObserver) checked(int)             {}
func (cacheObserver) restored(int64)          {}
func (cacheObserver) replayed()               {}
func (cacheObserver) openSync()               {}
func (cacheObserver) appendSync()             {}
func (cacheObserver) checkpointSync(bool)     {}
func (cacheObserver) indexSync(bool)          {}
