package wire

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"reflect"
	"sync"
	"testing"
)

// Test-only adapters also let the external tests supply real parent types,
// which import wire. No import of a parent or game in the production codec.
func CanonTestReference(v any) ([]byte, error) { return refCanonical(v) }

func CanonTestReflect(v any) ([]byte, error) {
	e := newEncoder()
	e.reflectOnly = true
	return e.value(nil, reflect.ValueOf(v), 0)
}

func CanonTestOwned(sample any) func(any) ([]byte, error) {
	return newPlans(reflect.TypeOf(sample)).canonical
}

func CanonTestParity(t testing.TB, v any) {
	t.Helper()
	want, err := refCanonical(v)
	for i, encode := range []func(any) ([]byte, error){CanonTestReflect, Canonical, CanonTestOwned(v)} {
		got, e := encode(v)
		if e != err || (got == nil) != (want == nil) || !bytes.Equal(got, want) {
			t.Fatalf("tier %d %T: got %d bytes, %v; want %d, %v", i+1, v, len(got), e, len(want), err)
		}
	}
}

// Fill both values and addressable slices, including invalid rows after valid
// ones. A nil Data interface is absent, a typed nil is present and invalid.
func TestCanonGenerated(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 33))
	for _, sample := range wireShapes {
		typ := reflect.TypeOf(sample)
		if typ.Kind() != reflect.Struct || typ == reflect.TypeFor[synthetic]() {
			continue
		}
		rows := reflect.MakeSlice(reflect.SliceOf(typ), 9, 9)
		e := newEncoder()
		if _, ok := e.generated(nil, rows.Index(0), 0); !ok {
			t.Fatalf("missing encoder for %v", typ)
		}
		if _, ok := e.generatedList(nil, rows.Interface(), 0); !ok {
			t.Fatalf("missing rows for %v", typ)
		}
		for i := range rows.Len() {
			x := rows.Index(i)
			fill(r, x, 0)
			CanonTestParity(t, x.Interface())
			CanonTestParity(t, x.Addr().Interface())
			CanonTestParity(t, rows.Interface())
		}
	}
	for _, v := range []any{Failure("USAGE"), largeResponse(), Request{Cmd: "table", Op: "configure", Policy: &Policy{}}, Response{V: 1, OK: true, Data: (*LogData)(nil)}} {
		CanonTestParity(t, v)
	}
}

type recursive struct {
	Next    *recursive           `json:",omitempty"`
	List    []recursive          `json:",omitzero"`
	Tree    map[string]recursive `json:",omitzero"`
	Payload any
}

func TestCanonRecursion(t *testing.T) {
	finite := recursive{Next: &recursive{Payload: json.Number("3")}, List: []recursive{{}}, Tree: map[string]recursive{"a": {Payload: json.RawMessage("[]")}}}
	ptr := &recursive{}
	ptr.Next = ptr
	list := recursive{List: make([]recursive, 1)}
	list.List[0] = list
	tree := recursive{Tree: map[string]recursive{}}
	tree.Tree["cycle"] = tree
	for i, v := range []any{finite, ptr, list, tree} {
		CanonTestParity(t, v)
		if _, err := Canonical(v); (err == nil) != (i == 0) {
			t.Fatalf("cycle %d: %v", i, err)
		}
	}
}

func TestCanonConcurrentPlans(t *testing.T) {
	type unknown struct{ Extra []int }
	values := []any{
		recursive{Payload: unknown{[]int{3, 1}}, Next: &recursive{}},
		[]synthetic{{Zero: []int{}, Any: json.RawMessage(`{"x":1}`)}},
		Request{Cmd: "expand"}, largeResponse(), Order{Value: 1},
		map[string]any{"b": unknown{}, "a": true}, []Track{{ID: "id", Value: MaxInt + 1}},
		json.RawMessage(`{"a":1,"a":2}`), json.RawMessage(`{"b":1,"a":[3]}`),
	}
	type result struct {
		b   []byte
		err error
	}
	want := make([]result, len(values))
	for i, v := range values {
		want[i].b, want[i].err = refCanonical(v)
	}
	shared := newPlans(reflect.TypeFor[recursive](), reflect.TypeFor[[]synthetic]())
	n := len(shared.entries)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for worker := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := range 3 * len(values) {
				i := (worker + j) % len(values)
				if j == 0 {
					i = 0
				}
				v := values[i]
				local := newPlans(reflect.TypeOf(v))
				for k, fn := range []func(any) ([]byte, error){Canonical, CanonTestReflect, shared.canonical, local.canonical, local.canonical} {
					b, err := fn(v)
					if err != want[i].err || !bytes.Equal(b, want[i].b) {
						t.Errorf("worker %d value %d encoder %d", worker, i, k)
						return
					}
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	if len(shared.entries) != n || shared.entries[reflect.TypeFor[unknown]()] != nil {
		t.Fatal("a miss changed the owner's plans")
	}
}

func TestCanonBadRaw(t *testing.T) {
	for _, s := range rawEdges {
		if _, err := refCanonicalJSON([]byte(s)); err == nil {
			continue
		}
		bad := json.RawMessage(s)
		good := json.RawMessage("null")
		for _, v := range []any{
			bad, &bad, []any{bad}, [2]json.RawMessage{good, bad}, []json.RawMessage{bad, good},
			map[string]json.RawMessage{"b": bad, "a": good}, map[string]any{"a": &bad},
			struct{ Raw json.RawMessage }{bad}, synthetic{Any: bad}, synthetic{Raw: bad},
			recursive{Next: &recursive{Payload: bad}}, Order{Value: bad}, Entity{Facets: Fields{"a": bad}},
		} {
			CanonTestParity(t, v)
			if _, e := Canonical(v); e == nil {
				t.Fatalf("accepted invalid raw in %T", v)
			}
		}
	}
}

func CanonTestParent(t *testing.T, sample any) {
	t.Helper()
	typ := reflect.TypeOf(sample)
	if _, ok := newEncoder().generated(nil, reflect.ValueOf(sample), 0); !ok {
		t.Fatalf("missing generated path for %v", typ)
	}
	r := rand.New(rand.NewPCG(119, 17))
	for i := 0; i < 256; i++ {
		x := reflect.New(typ)
		fill(r, x.Elem(), 0)
		CanonTestParity(t, x.Elem().Interface())
		CanonTestParity(t, x.Interface())
	}
}
