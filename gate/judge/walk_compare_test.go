package judge

import (
	"encoding/json"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestWalkCanonical(t *testing.T) {
	// Use the original exact check as a differential control, with explicit
	// expectations even when both decoders would accept the same JSON.
	check := func(t *testing.T, raw []byte, want bool) {
		t.Helper()
		var old, got walkUnit
		if exact(raw, &old) != want || exactWalk(raw, &got) != want {
			t.Fatal("canonicality mismatch")
		}
		if want && !reflect.DeepEqual(old, got) {
			t.Fatal("decoded observations changed")
		}
	}
	for _, s := range []string{
		`{"Reason":"","Decisions":0,"Coverage":null,"Rows":null}`,
		`{"Reason":"","Decisions":0,"Coverage":{},"Rows":[]}`,
		`{"Reason":"\u003c\u0026\u003e","Decisions":-1,"Coverage":{"\u003c":0,"x":2},"Rows":[{"Kind":""}]}`,
	} {
		check(t, []byte(s), true)
	}

	const prefix = `{"Reason":"terminal","Decisions":1,"Coverage":{"a":1,"z":0},"Rows":[`
	const last = `{"Kind":"pair","Request":"\"\\\n\u003c\u0026\u003e\u2028\u2029","Reply":"end","Exit":4,"Seq":2,"Seat":"A","Label":"é","A":"first","B":"second","Draws":1}`
	raw := prefix + strings.Repeat(`{"Kind":"view","Reply":"same"},`, 1024) + last + "]}"
	check(t, []byte(raw), true)
	for name, edit := range map[string][2]string{
		"metadata order":      {`"Reason":"terminal","Decisions":1`, `"Decisions":1,"Reason":"terminal"`},
		"metadata alias":      {`"Rows":`, `"rows":`},
		"duplicate coverage":  {`"a":1`, `"a":1,"a":1`},
		"unsorted coverage":   {`"a":1,"z":0`, `"z":0,"a":1`},
		"unknown metadata":    {`"Rows":`, `"Extra":null,"Rows":`},
		"omitted metadata":    {`"Coverage":{"a":1,"z":0},`, ""},
		"duplicate rows":      {`"Rows":`, `"Rows":[],"Rows":`},
		"last key alias":      {`"Draws"`, `"draws"`},
		"last duplicate":      {`"Draws":1`, `"Draws":0,"Draws":1`},
		"last extra":          {`"Draws":1`, `"Draws":1,"extra":true`},
		"last reorder":        {`"B":"second","Draws":1`, `"Draws":1,"B":"second"`},
		"last whitespace":     {`"Draws":1`, "\"Draws\":\n1"},
		"noncanonical escape": {`"end"`, `"\u0065nd"`},
		"unescaped html":      {`\u003c`, "<"},
		"invalid utf8":        {"é", "\xff"},
		"explicit zero":       {`"Draws":1`, `"Draws":0`},
		"null row":            {last, "null"},
	} {
		t.Run(name, func(t *testing.T) {
			changed := strings.Replace(raw, edit[0], edit[1], 1)
			if changed == raw {
				t.Fatal("missing mutation target")
			}
			check(t, []byte(changed), false)
		})
	}
	for _, s := range []string{raw[:len(raw)-1], raw + "\n", raw + " ", raw + "{}", raw + "\x00"} {
		check(t, []byte(s), false)
	}
}

// Compare the same in-memory bytes, including typed decode but excluding
// fixture construction and semantic checks. Run with -benchtime=1x -benchmem.
func BenchmarkWalkComparison(b *testing.B) {
	page := strings.Repeat("x", 8192)
	for _, count := range []int{64, 512} {
		u := walkUnit{Reason: "terminal", Decisions: 1, Coverage: map[string]int{"exit.0": 1}, Rows: make([]row, count)}
		for i := range u.Rows {
			u.Rows[i] = row{Kind: "pair", Seq: int64(i + 1), Reply: page, B: page}
		}
		raw, err := json.Marshal(u)
		if err != nil {
			b.Fatal(err)
		}
		for _, tc := range []struct {
			name    string
			compare func([]byte, *walkUnit) bool
		}{
			{"whole", func(b []byte, u *walkUnit) bool { return exact(b, u) }},
			{"incremental", exactWalk},
		} {
			b.Run(tc.name+"/"+strconv.Itoa(count), func(b *testing.B) {
				// Drop pooled encoder buffers left by fixture construction or a sibling.
				runtime.GC()
				runtime.GC()
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					var dst walkUnit
					if !tc.compare(raw, &dst) || len(dst.Rows) != count {
						b.Fatal("rejected fixture")
					}
				}
				b.ReportMetric(float64(len(raw)), "input-B")
			})
		}
	}
}
