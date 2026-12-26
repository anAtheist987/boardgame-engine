// Package evidence lets white inspect detached fact batches without adding
// private data accessors to the public journal.
package evidence

type Source func(int) (facts, issued []byte)

func (s Source) read(i int) ([]byte, []byte)                                 { return s(i) }
func Read(j interface{ read(int) ([]byte, []byte) }, i int) ([]byte, []byte) { return j.read(i) }
