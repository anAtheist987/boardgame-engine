package wire

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStringListGrowth(t *testing.T) {
	type id string
	for _, n := range []int{7, 8, 5000} {
		for _, first := range []id{"", "effect.1", id(strings.Repeat("a", 2048))} {
			ids := make([]id, n)
			ids[0] = first
			ids[n-1] = "a\"\\b\x00\n\u2028"
			checkGo(t, n, ids, true)
			ids[n-1] = "\xff"
			checkGo(t, n, ids, true)
		}
	}
	// json.Number has string kind but is never quoted.
	nums := [8]json.Number{"1", "2", "3", "4", "5", "6", "7", "8"}
	checkGo(t, 8, nums, true)
	for _, bad := range []json.Number{"08", "1.0", "9007199254740992"} {
		nums[7] = bad
		checkGo(t, 8, nums[:], true)
	}
}

func TestStringListAllocations(t *testing.T) {
	// Both fixed-width lists fit the bounded hint. A return to repeated
	// append growth adds many more reallocations to the longer list.
	type id string
	ids := make([]id, 5000)
	for i := range ids {
		ids[i] = "effect.00001"
	}
	allocs := func(rows []id) float64 {
		return testing.AllocsPerRun(10, func() {
			if _, err := Canonical(rows); err != nil {
				t.Fatal(err)
			}
		})
	}
	short, long := allocs(ids[:64]), allocs(ids)
	t.Logf("64 IDs %.0f allocs, 5000 IDs %.0f allocs", short, long)
	if long > short+2 {
		t.Fatal("long list repeatedly reallocated")
	}
}
