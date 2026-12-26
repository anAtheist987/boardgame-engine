package im

import (
	"iter"
	"slices"
)

const width = 64

// Vec is indexed from zero. Bounds are checked like a slice of capacity Len.
// Small vectors need no page table. A large vector may start or end inside
// a page after Sub. Pages always start at page boundaries in the original.
type Vec[T any] struct {
	data     []T
	pages    [][]T
	start, n int
}

func VecOf[T any](vs ...T) Vec[T] { return VecFrom(vs) }

func VecFrom[T any](s []T) Vec[T] { return owned(slices.Clone(s)) }

// owned takes exclusive ownership of a freshly allocated slice.
func owned[T any](s []T) Vec[T] {
	if len(s) <= width {
		return Vec[T]{data: s, n: len(s)}
	}
	pages := make([][]T, 0, (len(s)-1)/width+1)
	for page := range slices.Chunk(s, width) {
		pages = append(pages, page)
	}
	return Vec[T]{pages: pages, n: len(s)}
}

func (v Vec[T]) Len() int { return v.n }

func (v Vec[T]) At(i int) T {
	if v.pages == nil {
		return v.data[i]
	}
	if i < 0 || i >= v.n {
		panic("im.Vec: index out of range")
	}
	pos := v.start + i
	return v.pages[pos/width][pos%width]
}

func (v Vec[T]) All() iter.Seq2[int, T] {
	return func(yield func(int, T) bool) {
		for i := range v.n {
			if !yield(i, v.At(i)) {
				return
			}
		}
	}
}

func (v Vec[T]) Slice() []T {
	out := make([]T, v.n)
	v.copyTo(out)
	return out
}

func (v Vec[T]) copyTo(out []T) {
	if v.pages == nil {
		copy(out, v.data)
		return
	}
	at := copy(out, v.pages[0][v.start:])
	for _, page := range v.pages[1:] {
		at += copy(out[at:], page)
	}
}

func (v Vec[T]) Index(match func(T) bool) int {
	for i, x := range v.All() {
		if match(x) {
			return i
		}
	}
	return -1
}

func (v Vec[T]) Sub(lo, hi int) Vec[T] {
	if lo < 0 || lo > hi || hi > v.n {
		panic("im.Vec: slice bounds out of range")
	}
	if lo == hi {
		return Vec[T]{}
	}
	if v.pages == nil {
		return Vec[T]{data: v.data[lo:hi:hi], n: hi - lo}
	}
	first, last := v.start+lo, v.start+hi-1
	if first/width == last/width {
		end := last%width + 1
		return Vec[T]{data: v.pages[first/width][first%width : end : end], n: hi - lo}
	}
	return Vec[T]{pages: v.pages[first/width : last/width+1], start: first % width, n: hi - lo}
}

func (v Vec[T]) Set(i int, x T) Vec[T] {
	if v.pages == nil {
		out := v.Slice()
		out[i] = x
		return owned(out)
	}
	if i < 0 || i >= v.n {
		panic("im.Vec: index out of range")
	}
	pos := v.start + i
	v.pages = slices.Clone(v.pages)
	j := pos / width
	v.pages[j] = slices.Clone(v.pages[j])
	v.pages[j][pos%width] = x
	return v
}

func (v Vec[T]) Append(vs ...T) Vec[T] {
	if len(vs) == 0 {
		return v
	}
	if v.pages == nil {
		return owned(append(slices.Clip(v.data), vs...))
	}
	// Never append into spare capacity, including the hidden suffix of Sub.
	end := v.start + v.n
	full := end / width
	pages := make([][]T, full, (end+len(vs)-1)/width+1)
	copy(pages, v.pages[:full])
	v.n += len(vs)
	if used := end % width; used != 0 {
		count := min(width-used, len(vs))
		pages = append(pages, append(v.pages[full][:used:used], vs[:count]...))
		vs = vs[count:]
	}
	for page := range slices.Chunk(vs, width) {
		pages = append(pages, slices.Clone(page))
	}
	v.pages = pages
	return v
}

func (v Vec[T]) Insert(i int, x T) Vec[T] {
	if i == v.n {
		return v.Append(x)
	}
	if v.pages == nil {
		return owned(slices.Insert(slices.Clip(v.data), i, x))
	}
	out := make([]T, v.n+1)
	v.Sub(0, i).copyTo(out[:i])
	out[i] = x
	v.Sub(i, v.n).copyTo(out[i+1:])
	return owned(out)
}

func (v Vec[T]) Delete(i int) Vec[T] { return owned(slices.Delete(v.Slice(), i, i+1)) }

func (v Vec[T]) Equal(w Vec[T]) bool {
	if v.n != w.n {
		return false
	}
	for i, x := range v.All() {
		if any(x) != any(w.At(i)) {
			return false
		}
	}
	return true
}
