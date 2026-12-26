package client

import (
	"os"
	"strings"
	"testing"

	"bge.invalid/engine/seat"
	"bge.invalid/engine/wire"
)

func TestPinnedSearchWire(t *testing.T) {
	read := pinnedReader(t, "BGE")
	o := pinnedCommand(t, "zh", "rule BGE --regex --grep=[;echo --human")
	var out strings.Builder
	if o.sendSeat(&out, read) != wire.ExitUsage || !strings.HasSuffix(out.String(), "  bge rule BGE --grep= --human\n") {
		t.Fatal("expected a literal search of the same book")
	}
	// Parse checks the flag packet. Transport encodes the typed request
	// again, so a present but empty string must survive both decoders.
	search := pinnedCommand(t, "zh", "bge rule BGE --grep= --human")
	packet, err := wire.Canonical(search.Request)
	if err != nil || string(packet) != `{"cmd":"rule","game":"BGE","grep":"","regex":false,"v":1}` {
		t.Fatalf("normalized search: %s, %v", packet, err)
	}
	q, err := wire.DecodeRequest(packet)
	if err != nil || q.Grep == nil || *q.Grep != "" || q.Regex || q.Ref != "" {
		t.Fatal("lost empty literal")
	}
	packet, err = wire.Canonical(read(q))
	if err != nil {
		t.Fatal(err)
	}
	reply, err := wire.DecodeResponse(packet)
	data, ok := reply.Data.(wire.GrepData)
	if err != nil || !seat.Matches(q, reply) || !ok || len(data.Hits) == 0 {
		t.Fatal("expected pinned wire entries")
	}
	for _, hit := range data.Hits {
		entry, ok := read(wire.Request{V: q.V, Cmd: q.Cmd, Game: q.Game, Ref: hit.Ref}).Data.(wire.RuleData)
		if !ok || entry.Entry.Ref != hit.Ref || entry.Entry.Title != hit.Title {
			t.Fatal("hit did not resolve on the same snapshot")
		}
	}
	t.Logf("%d BGE hits resolved", len(data.Hits))
}

func TestPinnedSearchPartialSeat(t *testing.T) {
	// Exercise the public routing guard and binding failure without dialing.
	t.Chdir(t.TempDir())
	for _, k := range []string{"BGE_ENDPOINT", "BGE_MATCH", "BGE_SEAT"} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	if !Unbound() {
		t.Fatal("expected an unbound test directory")
	}
	for _, k := range []string{"BGE_MATCH", "BGE_SEAT", "BGE_ENDPOINT"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, "partial")
			o := pinnedCommand(t, "en", "rule BGE --grep= --human")
			if _, err := seat.ResolveEndpoint(); err == nil {
				t.Fatal("accepted a partial seat")
			}
			var out strings.Builder
			if Unbound() || o.NoBinding(&out) != wire.ExitNotYours || strings.Contains(out.String(), "bge rule") {
				t.Fatal("partial binding allowed a public lookup")
			}
		})
	}
}

func TestPinnedSearchTitle(t *testing.T) {
	o := pinnedCommand(t, "zh", "rule demo --regex --grep=absent --human")
	c := &searchCopyCatalog{override: true}
	o.Catalog = c
	read := pinnedReader(t, "DEMO")
	var seatText, publicText strings.Builder
	if o.sendSeat(&seatText, read) != wire.ExitOK || c.calls != 1 ||
		o.Write(&publicText, read(o.Request), "") != wire.ExitOK || seatText.String() != publicText.String() {
		t.Fatal("changed title search advice")
	}
}
