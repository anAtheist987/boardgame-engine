package wire

import (
	"bytes"
	"encoding/json"
	"flag"
	"math/rand/v2"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unsafe"
)

// Keep raw title data out of source, test failures and the on-disk fuzz
// corpus. The optional external test supplies it once, indexed in tape order.
var CanonTapeSeeds func(testing.TB) [][]byte

var (
	canonCases = flag.Int("canon.cases", 200000, "number of differential cases")
	canonStart = flag.Int("canon.start", 0, "first deterministic case number")
)

type embedded struct{ Hidden int }
type Shape struct{ N int }
type synthetic struct {
	Shape
	embedded
	private    int
	Ignored    float64           `json:"-"`
	Zero       []int             `json:"zero,omitzero"`
	Empty      []int             `json:"empty,omitempty"`
	Map        map[string]string `json:"map,omitzero"`
	Multi      string            `json:"multi,omitempty,omitzero"`
	EmptyArray [0]int            `json:",omitempty"`
	ZeroArray  [2]int            `json:",omitzero"`
	Struct     Shape             `json:",omitempty"`
	Maybe      *int              `json:",omitzero"`
	Any        any               `json:",omitempty"`
	Raw        json.RawMessage   `json:",omitzero"`
}

type namedKey string
type namedInt int

// Include aliases through their underlying types. Scalar and Data are
// generated in interface slots, including all concrete result variants.
var wireShapes = []any{
	Request{}, Config{}, Step{}, Action{}, Slot{}, Option{}, ActionNode{},
	View{}, Entity{}, Zone{}, Track{}, Panel{}, Prompt{}, Control{}, VisibleEvent{},
	StreamEvent{}, Stop{}, Now{}, Links{}, Reject{}, CommitReceipt{}, Response{},
	ViewData{}, ExpandData{}, PreviewData{}, WriteData{}, LogData{}, WaitData{},
	DoctorData{}, Check{}, Entry{}, Citation{}, Ruling{}, Hit{}, ChainStep{},
	RuleData{}, GrepData{}, WhyData{}, Policy{}, Order{}, Channel{}, Message{},
	Ack{}, StatusData{}, ActivityData{}, ConfigureData{}, RevokeData{}, SendData{}, InboxData{},
	ID(""), Int(0), Refs{}, Fields{}, Path{}, Exit(0), synthetic{}, map[namedKey]any{}, []any{},
}

var rawEdges = []string{
	"", " ", "null", "true", "false", "null true", "\xef\xbb\xbf{}", " \t\r\n[ 1, {} ] ",
	"0", "-0", "-00", "01", "+1", "1e0", "1.0", "1E9", "-", "--2", "9007199254740991", "-9007199254740991",
	"9007199254740992", "-9007199254740992", "18446744073709551616", "-99999999999999999999",
	`{"":0,"":1}`, `{"aa":1,"aa":2}`, `{"aa":1,"a\u0061":1}`, `{"z":2,"a":1}`,
	`{"a":1,"aa":2,"ab":[true,false,null,{},[]]}`, `{"\u000a":1,"!":2,"\"":3}`,
	`{"é":0,"é":1}`, `{"😀":1,"\ud83d\ude00":0}`,
	`"\ud83d\ude00"`, `"\uD83D"`, `"\uDC00"`, `"\\uD800"`, `"\u00AF"`, `"\/"`, `"\b\f\n\r\t"`,
	`"\u001f\u0000\\\""`, `"\u001F"`, `"\u0020"`, `"\u001g"`, `"\u000"`, `"\q"`, `"unterminated`,
	"\"\x00\"", "\"\xff\"", "\"\xed\xa0\x80\"", "\"\xf0\x80\x80\x80\"", `"�"`,
	"[1,]", "[,2]", "{]", "[}", "1x", "truefalse", "[]{}", `{"a" 1}`, `{"a":1,}`,
}

func checkGo(t *testing.T, n int, x any, digest bool) {
	want, err := refCanonical(x)
	got, e := Canonical(x)
	if e != err || (got == nil) != (want == nil) || !bytes.Equal(got, want) {
		t.Fatalf("Canonical case %d %T: got (%d bytes, %v), want (%d bytes, %v)", n, x, len(got), e, len(want), err)
	}
	if digest {
		d, err := refDigest(x)
		g, e := Digest(x)
		if e != err || g != d {
			t.Fatalf("Digest case %d %T", n, x)
		}
	}
}

func checkRaw(t *testing.T, n int, p []byte) {
	want, err := refCanonicalJSON(p)
	got, e := CanonicalJSON(p)
	if e != err || (got == nil) != (want == nil) || !bytes.Equal(got, want) {
		t.Fatalf("CanonicalJSON case %d: got (%d bytes, %v), want (%d bytes, %v)", n, len(got), e, len(want), err)
	}
}

func TestCanonControls(t *testing.T) {
	t.Run("shared-prefix", func(t *testing.T) {
		checkGo(t, 0, struct{ PrefixZ, PrefixA int }{1, 2}, true)
	})
	t.Run("present-empty", func(t *testing.T) {
		checkGo(t, 1, synthetic{Zero: []int{}, Empty: []int{}}, true)
	})
	t.Run("duplicate-raw", func(t *testing.T) {
		checkGo(t, 2, json.RawMessage(`{"a":1,"a":2}`), true)
	})
}

func TestCanonEdges(t *testing.T) {
	var nilInt *int
	var ptr any = nilInt
	for i, x := range []any{
		nil, nilInt, &ptr, (*any)(nil), Fields(nil), []int(nil), []byte{0, 128, 255},
		map[int]bool(nil), map[namedKey]string{"\xff": "x"}, map[string]int{"": 0},
		json.RawMessage(nil), json.RawMessage{}, (*json.RawMessage)(nil), json.Number(""), int64(-MaxInt - 1), ^uint64(0),
		Request{Cmd: "expand"}, Request{Cmd: "log"}, Request{Cmd: "table", Op: "configure", Policy: &Policy{}},
		Request{Cmd: "rule", Grep: new(string)}, Response{}, Failure("USAGE"), Response{V: 1, OK: true, Data: (*LogData)(nil)},
		Entity{Facets: Fields{"bad key": true}}, Panel{Props: Fields{"ok": uint(1)}}, Order{Value: namedInt(1)},
		ChainStep{After: Fields{"a": nil}}, Config{Variants: Fields{"v": []string{}}}, VisibleEvent{Fields: Fields{"v": json.Number("1")}},
		struct {
			Private int    `json:"a\\b"`
			Extra   string `json:"a\"b"`
		}{1, "text"},
		synthetic{Shape: Shape{1}, embedded: embedded{2}, private: 3, Map: map[string]string{}, Any: nilInt},
	} {
		checkGo(t, i, x, true)
	}
	for i, s := range rawEdges {
		checkRaw(t, i, []byte(s))
		checkGo(t, i, json.RawMessage(s), true)
		checkGo(t, i, json.Number(s), true)
	}
	for i := 0; i < 256; i++ {
		checkGo(t, i, string([]byte{byte(i)}), true)
		checkRaw(t, i, []byte{'"', byte(i), '"'})
		checkRaw(t, i, []byte(`"\u00`+string("0123456789abcdef"[i/16])+string("0123456789abcdef"[i%16])+`"`))
	}
	for _, src := range [][]byte{[]byte(`{"a":1}`), []byte(` [3] `)} {
		for _, fn := range []func([]byte) ([]byte, error){CanonicalJSON, func(p []byte) ([]byte, error) { return Canonical(json.RawMessage(p)) }} {
			copyOf := bytes.Clone(src)
			got, err := fn(src)
			if err != nil || !bytes.Equal(copyOf, src) {
				t.Fatal("mutated or rejected source")
			}
			got[0] = '?'
			if !bytes.Equal(copyOf, src) {
				t.Fatal("output aliases source")
			}
		}
	}
}

// Build conflicting tags dynamically so go vet still checks every static DTO.
func tagShapes() []reflect.Type {
	var types []reflect.Type
	kinds := []any{
		false, "", int(0), int8(0), int16(0), int32(0), int64(0), uint(0), uint8(0), uint16(0), uint32(0), uint64(0),
		uintptr(0), float32(0), float64(0), complex64(0), complex128(0), (chan int)(nil), (func())(nil), unsafe.Pointer(nil),
		[]int{}, [0]int{}, [2]int{}, map[string]int{}, map[int]int{}, Shape{}, (*Shape)(nil), json.Number(""), json.RawMessage(nil), nil,
	}
	for _, x := range kinds {
		typ := reflect.TypeOf(x)
		if typ == nil {
			typ = reflect.TypeFor[any]()
		}
		for _, opt := range []string{"", ",omitempty", ",omitzero", ",omitempty,omitzero"} {
			f := reflect.StructField{Name: "A", Type: typ, Tag: reflect.StructTag(`json:"same` + opt + `"`)}
			types = append(types, reflect.StructOf([]reflect.StructField{f}))
			types = append(types, reflect.StructOf([]reflect.StructField{f, {Name: "B", Type: reflect.TypeFor[int](), Tag: `json:"same,omitzero"`}}))
		}
	}
	return append(types, reflect.StructOf([]reflect.StructField{
		{Name: "A", Type: reflect.TypeFor[int](), Tag: `json:"\xff,omitempty"`},
	}))
}

var shapes = tagShapes()

func TestCanonPlans(t *testing.T) {
	for i, typ := range shapes {
		e := newEncoder()
		for repeat := range 3 {
			v := reflect.New(typ).Elem()
			if repeat != 0 {
				fill(rand.New(rand.NewPCG(uint64(i), uint64(repeat))), v, 0)
			}
			if v.NumField() == 2 && repeat == 2 {
				v.Field(1).SetInt(1)
			}
			want, err := refCanonical(v.Interface())
			for range 2 {
				got, gerr := e.value(nil, v, 0)
				if gerr != err || !bytes.Equal(got, want) {
					t.Fatalf("cold/warm plan %d pass %d", i, repeat)
				}
			}
		}
	}
	for i := range 8 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			for range 10 {
				checkGo(t, i, []synthetic{{}, {Any: json.RawMessage("0")}}, true)
			}
		})
	}
}

func TestCanonDepth(t *testing.T) {
	// Probe each virtual level separately, including the special dynamic
	// type switch on a boxed RawMessage / Number and nil interfaces.
	for _, x := range []any{
		nil, (*int)(nil), []any{nil}, []any{json.RawMessage("0")}, []any{json.Number("1")},
		json.RawMessage("[[]]"), Fields{"k": nil}, map[string]string{"k": "v"},
		struct{}{}, struct{ A any }{}, struct{ A any }{json.Number("0")}, struct{ A json.RawMessage }{[]byte("null")},
		Request{Cmd: "expand"}, Request{Cmd: "log"}, Request{Cmd: "rule", Grep: new(string)},
		Request{Cmd: "table", Op: "configure", Policy: &Policy{}}, Entity{Facets: Fields{"v": 1}},
	} {
		for depth := 9985; depth <= 10001; depth++ {
			v := reflect.ValueOf(x)
			want, err := refappendValue(nil, v, depth)
			got, e := newEncoder().value(nil, v, depth)
			if e != err || !bytes.Equal(got, want) {
				t.Fatalf("depth %d %T", depth, x)
			}
		}
	}
	for _, n := range []int{4999, 5000, 5001, 10000, 10001} {
		p := []byte(strings.Repeat("[", n) + "0" + strings.Repeat("]", n))
		checkRaw(t, n, p)
		checkGo(t, n, json.RawMessage(p), false)
	}
	type node struct{ Next *node }
	root := &node{}
	root.Next = root
	checkGo(t, 0, root, false)
	m := Fields{}
	m["self"] = m
	checkGo(t, 1, m, false)
}

func TestCanonNestedObjects(t *testing.T) {
	// Reorder both the child and its parent, including objects wider than
	// the initial span capacity. The original backing array must survive
	// even if a later member forces the strict decoder fallback.
	for _, tail := range []string{`"a":0`, `"z":0`, `"\\":1`, `"\u007a":2`, `"x": 3`, `"":null`, `"x":false,`} {
		for n := 1; n <= 32; n++ {
			var b strings.Builder
			b.WriteString(`{"z":[{"zz":12,"aa":"\u000a"},`)
			b.WriteByte('{')
			for i := n; i > 0; i-- {
				b.WriteString(`"prefix` + strconv.Itoa(i) + `":{"2":null,"1":false},`)
			}
			b.WriteString(`"prefix":[]}],` + tail + `}`)
			p := []byte(b.String())
			checkRaw(t, n, p)
			checkGo(t, n, []any{json.RawMessage(p), json.RawMessage(p)}, true)
			if string(p) != b.String() {
				t.Fatal("modified input while sorting")
			}
		}
	}
}

func TestCanonReceipts(t *testing.T) {
	r := largeResponse()
	h, err := refDigest(r.Data.(ViewData).View)
	if err != nil {
		t.Fatal(err)
	}
	r.Receipt = &CommitReceipt{CommandID: "abcdefghijklmnop", Rev: r.Rev, Events: [2]int64{1, 2}, ViewHash: h}
	checkGo(t, 0, r, true)
	if _, err = Canonical(r); err != nil {
		t.Fatal("rejected reference receipt")
	}
	r.Receipt.ViewHash += "0"
	checkGo(t, 1, r, true)
	if _, err = Canonical(r); err == nil {
		t.Fatal("accepted changed receipt")
	}
}

func randomString(r *rand.Rand) string {
	a := [...]string{"", "a", "x", "aa", "ab", "A", "0", "a:b", "1", "-0", "é", "é", "𐀀", "\ue000", "\x00\t\n", `\"`, "\xff", " "}
	if r.IntN(4) == 0 {
		return strconv.FormatUint(r.Uint64(), 36)
	}
	return a[r.IntN(len(a))]
}

func randomScalar(r *rand.Rand) any {
	switch r.IntN(10) {
	case 0:
		return nil
	case 1:
		return (*int)(nil)
	case 2:
		return json.Number(randomString(r))
	case 3:
		return json.RawMessage(rawEdges[r.IntN(len(rawEdges))])
	case 4:
		return uint64(r.Uint64())
	case 5:
		return int64(r.Uint64() & MaxInt)
	case 6:
		return r.IntN(2) == 0
	case 7:
		return int(r.Int32())
	default:
		return randomString(r)
	}
}

func fill(r *rand.Rand, v reflect.Value, d int) {
	if d > 7 || r.IntN(5) == 0 {
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if f := v.Field(i); f.CanSet() {
				fill(r, f, d+1)
			}
		}
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(r, v.Elem(), d+1)
	case reflect.String:
		v.SetString(randomString(r))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		a := [...]int64{-MaxInt - 1, -MaxInt, -1, 0, 1, MaxInt, MaxInt + 1, int64(r.Int32())}
		v.SetInt(a[r.IntN(len(a))])
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		a := [...]uint64{0, 1, MaxInt, MaxInt + 1, r.Uint64()}
		v.SetUint(a[r.IntN(len(a))])
	case reflect.Interface:
		if v.Type() == reflect.TypeFor[Data]() {
			values := []Data{ViewData{}, ExpandData{}, PreviewData{}, WriteData{}, LogData{}, WaitData{}, DoctorData{}, RuleData{}, GrepData{}, WhyData{}, StatusData{}, ActivityData{}, ConfigureData{}, RevokeData{}, SendData{}, InboxData{}}
			x := reflect.New(reflect.TypeOf(values[r.IntN(len(values))]))
			fill(r, x.Elem(), d+1)
			if r.IntN(2) == 0 {
				x = x.Elem()
			}
			v.Set(x)
		} else if x := randomScalar(r); x != nil {
			v.Set(reflect.ValueOf(x))
		}
	case reflect.Slice:
		if v.Type() == reflect.TypeFor[json.RawMessage]() {
			v.SetBytes([]byte(rawEdges[r.IntN(len(rawEdges))]))
			return
		}
		v.Set(reflect.MakeSlice(v.Type(), r.IntN(3), 2))
		fallthrough
	case reflect.Array:
		for i := 0; i < v.Len(); i++ {
			fill(r, v.Index(i), d+1)
		}
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		for range r.IntN(4) {
			k, x := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
			fill(r, k, d+1)
			fill(r, x, d+1)
			v.SetMapIndex(k, x)
		}
	}
}

func randomGo(r *rand.Rand) any {
	switch r.IntN(8) {
	case 0:
		return randomScalar(r)
	case 1:
		p := &Policy{}
		return Request{Cmd: []string{"expand", "log", "rule", "table"}[r.IntN(4)], Op: "configure", Policy: p, Grep: new(string), Limit: int64(r.IntN(2))}
	case 2:
		x := make([]any, r.IntN(6))
		for i := range x {
			x[i] = randomScalar(r)
		}
		return x
	}
	typ := reflect.TypeOf(wireShapes[r.IntN(len(wireShapes))])
	if r.IntN(3) == 0 {
		typ = shapes[r.IntN(len(shapes))]
	}
	v := reflect.New(typ)
	fill(r, v.Elem(), 0)
	if r.IntN(4) == 0 {
		return v.Interface()
	}
	return v.Elem().Interface()
}

func TestCanonEscapedKeys(t *testing.T) {
	m := map[string]any{"": "", "!": 1, "a": 2, "\"": 3, "\\": 4, "\n\\\"": 5, "\r\n": 6}
	for i := 0; i < 32; i++ {
		m["prefix"+string(rune(i))+"a"] = i
		m[string(rune(i))] = i
	}
	p, err := refCanonical(m)
	if err != nil {
		t.Fatal(err)
	}
	s := rawScanner{b: p}
	if !s.value(0) || s.i != len(p) {
		t.Fatal("did not recognize canon-v1 escaped keys")
	}
	checkRaw(t, 0, p)
	for i, x := range []string{
		`{"!":1,"\"":2,"\u0000":0}`,
		`{"a\\":0,"a\"":1,"a\u000a":2,"a":3}`,
		`{"\u001f":0,"\u001f":1}`,
		`{"\u000a":1,"\n":0}`,
		`{"z":[{"\u001b":1,"\u0001":2}],"a":""}`,
	} {
		checkRaw(t, i, []byte(x))
	}
}
