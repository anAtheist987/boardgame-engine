package im_test

import (
	"encoding/json"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"bge.invalid/engine/toolkit/im"
)

// Keep every version and an independent copy of its reference contents.
func TestPersistent(t *testing.T) {
	n := 100_000
	if testing.Short() {
		n = 5_000
	}
	r := rand.New(rand.NewPCG(97, 45))
	type version struct {
		v     im.Vec[int]
		m     im.Map[int, int]
		s     im.Set[int]
		o     im.Opt[int]
		list  []int
		dict  map[int]int
		set   map[int]bool
		value int
		some  bool
	}
	history := make([]version, 0, n)
	var cur version
	list := []int{}
	dict := map[int]int{}
	set := map[int]bool{}
	check := func(i int, x version) {
		if x.v.Len() != len(x.list) || !slices.Equal(x.v.Slice(), x.list) || !x.v.Equal(im.VecFrom(x.list)) {
			t.Fatalf("vector at %d", i)
		}
		for j, v := range x.v.All() {
			if x.list[j] != v || x.v.At(j) != v {
				t.Fatalf("element at %d", i)
			}
		}
		match := func(v int) bool { return v%5 == 0 }
		if x.v.Index(match) != slices.IndexFunc(x.list, match) {
			t.Fatalf("index at %d", i)
		}
		keys := slices.Sorted(maps.Keys(x.dict))
		if x.m.Len() != len(keys) || !slices.Equal(x.m.Keys().Slice(), keys) || !x.m.Equal(im.MapFrom(x.dict)) {
			t.Fatalf("map at %d", i)
		}
		j := 0
		for k, v := range x.m.All() {
			a, ok := x.m.Get(k)
			if !ok || !x.m.Has(k) || a != v || k != keys[j] || v != x.dict[k] {
				t.Fatalf("entry at %d", i)
			}
			j++
		}
		if j != len(keys) || x.m.Has(-1) {
			t.Fatalf("key count at %d", i)
		}
		ks := slices.Sorted(maps.Keys(x.set))
		if x.s.Len() != len(ks) || !slices.Equal(slices.Collect(x.s.All()), ks) || !x.s.Equal(im.SetFrom(ks)) || x.s.Has(-1) {
			t.Fatalf("set at %d", i)
		}
		for _, k := range ks {
			if !x.s.Has(k) {
				t.Fatalf("membership at %d", i)
			}
		}
		v, ok := x.o.Get()
		expected := im.None[int]()
		fallback := -1
		if x.some {
			expected = im.Some(x.value)
			fallback = x.value
		}
		if v != x.value || ok != x.some || x.o.Or(-1) != fallback || !expected.Equal(x.o) {
			t.Fatalf("optional at %d", i)
		}
	}
	for i := range n {
		k, x := r.IntN(16), r.IntN(1000)
		j := r.IntN(len(list) + 1)
		switch op := r.IntN(5); {
		case op == 0:
			cur.v = cur.v.Insert(j, x)
			list = slices.Insert(list, j, x)
		case op == 1:
			hi := j + r.IntN(len(list)-j+1)
			cur.v = cur.v.Sub(j, hi).Append(x)
			list = append(slices.Clone(list[j:hi]), x)
		case op == 2 && j < len(list):
			cur.v = cur.v.Delete(j)
			list = slices.Delete(list, j, j+1)
		case op == 3 && j < len(list):
			cur.v = cur.v.Set(j, x)
			list[j] = x
		default:
			cur.v = cur.v.Append(k, x)
			list = append(list, k, x)
		}
		if r.IntN(2) == 0 {
			cur.m = cur.m.Put(k, x)
			dict[k] = x
		} else {
			cur.m = cur.m.Delete(k)
			delete(dict, k)
		}
		if r.IntN(2) == 0 {
			cur.s = cur.s.With(k)
			set[k] = true
		} else {
			cur.s = cur.s.Without(k)
			delete(set, k)
		}
		if r.IntN(2) == 0 {
			cur.o, cur.value, cur.some = im.Some(x), x, true
		} else {
			cur.o, cur.value, cur.some = im.None[int](), 0, false
		}
		cur.list, cur.dict, cur.set = slices.Clone(list), maps.Clone(dict), maps.Clone(set)
		check(i, cur)
		history = append(history, cur)
	}
	for i, x := range history {
		check(i, x)
	}
}

func TestAliases(t *testing.T) {
	a := []int{1, 2, 3}
	v, s := im.VecFrom(a), im.SetFrom(a)
	d := map[int]int{1: 2, 2: 3}
	m := im.MapFrom(d)
	a[0], d[1] = 9, 9
	v.Slice()[0], s.Slice()[0], m.Pairs()[0].Value = 8, 8, 8
	sub := v.Sub(0, 1)
	if !sub.Append(4).Equal(im.VecOf(1, 4)) || !sub.Insert(0, 3).Equal(im.VecOf(3, 1)) {
		t.Fatal("sub")
	}
	oldV, oldS, oldM := v, s, m
	var vs, ss, ms []int
	for i, x := range v.All() {
		v = v.Set(i, 0)
		vs = append(vs, x)
	}
	for x := range s.All() {
		s = s.Without(x)
		ss = append(ss, x)
	}
	for k, x := range m.All() {
		m = m.Delete(k)
		ms = append(ms, x)
	}
	if !slices.Equal(vs, []int{1, 2, 3}) || !slices.Equal(vs, ss) || !slices.Equal(ms, []int{2, 3}) ||
		!oldV.Equal(im.VecOf(1, 2, 3)) || !oldS.Equal(im.SetOf(3, 2, 1, 1)) || !oldM.Equal(m.Put(2, 3).Put(1, 2)) {
		t.Fatal("input/output or iterator alias")
	}
	for range oldM.All() {
		break
	}
	for range oldS.All() {
		break
	}
	for range oldV.All() {
		break
	}
	if oldV.Equal(v) || oldM.Equal(m) || oldS.Equal(s) || im.Some(0).Equal(im.None[int]()) {
		t.Fatal("false equality")
	}
	for _, f := range []func(){func() { sub.Sub(0, 2) }, func() { sub.At(1) }, func() { sub.Set(-1, 2) }, func() { v.Insert(4, 2) }, func() { v.Delete(3) }} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("bounds check missed")
				}
			}()
			f()
		}()
	}
}

func TestJSON(t *testing.T) {
	for _, tc := range []struct {
		x    any
		want string
	}{
		{im.Vec[byte]{}, "[]"}, {im.VecOf[byte](3, 2), "[3,2]"}, {im.SetOf[byte](3, 2, 3), "[2,3]"},
		{im.MapFrom(map[int]string{10: "ten", -2: "a"}), `[[-2,"a"],[10,"ten"]]`},
		{im.None[int](), "null"}, {im.Some(0), "0"}, {im.Some(im.VecOf("x")), `["x"]`},
		{im.Map[string, bool]{}, "[]"}, {im.Set[int]{}, "[]"},
	} {
		raw, err := json.Marshal(tc.x)
		if err != nil || string(raw) != tc.want {
			t.Fatalf("%T: %s %v", tc.x, raw, err)
		}
		dst := reflect.New(reflect.TypeOf(tc.x)).Interface()
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatal(err)
		}
		if next, err := json.Marshal(dst); err != nil || string(next) != tc.want {
			t.Errorf("round trip %s", raw)
		}
	}
	m := im.MapFrom(map[int]int{2: 3})
	for _, bad := range []string{"null", "{}", "[[1]]", "[[1,2,3]]", "[[1,2],[1,3]]", "[[2,3],[1,2]]", `[["x",0]]`, `[[0,"x"]]`} {
		if json.Unmarshal([]byte(bad), &m) == nil || !m.Equal(im.MapFrom(map[int]int{2: 3})) {
			t.Fatalf("accepted or changed on %s", bad)
		}
	}
}

type Vec[T any] struct{ data []T }
type alias im.Vec[int]
type promoted struct {
	im.Vec[int]
	bad []int
}
type recursive struct{ Children im.Vec[recursive] }
type cycle struct {
	Children im.Map[string, cycle]
	Bad      *int
}
type link struct{ Next *link }
type hidden struct {
	a int
	b []byte
}
type box[T any] struct{ inner [2]im.Opt[T] }

func TestProof(t *testing.T) {
	if im.Proof(nil) == nil {
		t.Fatal("nil")
	}
	if err := im.ProofOf[recursive](); err != nil {
		t.Fatal(err)
	}
	for _, x := range []any{true, "", int(0), int8(0), int16(0), int32(0), int64(0), uint(0), uint8(0), uint16(0), uint32(0), uint64(0), uintptr(0),
		struct{}{}, [4]string{}, box[bool]{}, im.Vec[int]{}, im.Set[int]{}, im.Map[string, int]{}, im.Opt[int]{}, box[im.Map[string, im.Vec[im.Set[uint]]]]{}, struct {
			recursive
			private [4]int
		}{}} {
		if err := im.Proof(reflect.TypeOf(x)); err != nil {
			t.Errorf("%T: %v", x, err)
		}
	}
	reject := func(typ reflect.Type, path string) {
		if err := im.Proof(typ); err == nil || !strings.HasPrefix(err.Error(), path+":") {
			t.Errorf("%v: want %s, got %v", typ, path, err)
		}
	}
	for _, tc := range []struct {
		x    any
		path string
	}{
		{Vec[int]{}, "$.data"}, {alias{}, "$.data"}, {promoted{}, "$.bad"}, {link{}, "$.Next"}, {cycle{}, "$.Bad"},
		{struct{ hidden }{}, "$.hidden.b"}, {im.Map[string, hidden]{}, "$.Value.b"}, {im.Map[float32, int]{}, "$.Key"},
		{im.Set[float64]{}, "$[]"}, {im.Vec[any]{}, "$[]"}, {box[json.RawMessage]{}, "$.inner[].Value"},
		{im.Opt[[]int]{}, "$.Value"}, {[0]*int{}, "$[]"}, {struct{ _ []byte }{}, "$._"},
	} {
		reject(reflect.TypeOf(tc.x), tc.path)
	}
	unsafeMethod, _ := reflect.TypeFor[reflect.Value]().MethodByName("UnsafePointer")
	for _, bad := range []reflect.Type{reflect.TypeFor[float32](), reflect.TypeFor[float64](), reflect.TypeFor[complex64](), reflect.TypeFor[complex128](),
		reflect.TypeFor[chan int](), reflect.TypeFor[func()](), reflect.TypeFor[error](), reflect.TypeFor[any](), reflect.TypeFor[map[int]int](),
		reflect.TypeFor[*int](), reflect.TypeFor[[]int](), unsafeMethod.Type.Out(0)} {
		reject(reflect.StructOf([]reflect.StructField{{Name: "Deep", Type: reflect.ArrayOf(2, bad)}}), "$.Deep[]")
	}
}

func BenchmarkContainers(b *testing.B) {
	for _, n := range []int{8, 64, 512, 4096} {
		a := make([]int, n)
		d := map[int]int{}
		for i := range a {
			a[i] = i
			d[i] = i
		}
		v, m, s, o := im.VecFrom(a), im.MapFrom(d), im.SetFrom(a), im.Some(n)
		i := n / 2
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.Run("Vec/read", func(b *testing.B) {
				for b.Loop() {
					v.At(i)
				}
			})
			b.Run("Vec/update", func(b *testing.B) {
				for b.Loop() {
					v.Set(i, n)
				}
			})
			b.Run("Map/read", func(b *testing.B) {
				for b.Loop() {
					m.Get(i)
				}
			})
			b.Run("Map/update", func(b *testing.B) {
				for b.Loop() {
					m.Put(i, n)
				}
			})
			b.Run("Set/read", func(b *testing.B) {
				for b.Loop() {
					s.Has(i)
				}
			})
			b.Run("Set/update", func(b *testing.B) {
				for b.Loop() {
					s.Without(i)
				}
			})
			b.Run("Opt/read", func(b *testing.B) {
				for b.Loop() {
					o.Get()
				}
			})
			b.Run("Opt/update", func(b *testing.B) {
				for b.Loop() {
					im.Some(i)
				}
			})
		})
	}
}
