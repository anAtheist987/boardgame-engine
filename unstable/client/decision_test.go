package client

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"bge.invalid/engine/kernel/wire"
)

func TestInspectCurrentProjection(t *testing.T) {
	a, b := "A", "B"
	v := wire.View{
		Zones: []wire.Zone{{ID: "box", Kind: "storage", Owner: &a}},
		Entities: []wire.Entity{
			{ID: "mine", Kind: "piece", Owner: &a, At: "box", Facets: wire.Fields{"name": "Zero", "cost": int64(0)}},
			{ID: "seen", Kind: "piece", Owner: &b, At: "box", Facets: wire.Fields{"owner": "A", "value": ""}},
			{ID: "loose", Kind: "piece", At: "map", Facets: wire.Fields{"value": "unknown"}},
			{ID: "other", Kind: "count", Owner: &a, At: "map", Facets: wire.Fields{"cost": int64(4)}},
		},
		Tracks: []wire.Track{{ID: "funds", Min: -1, Max: 8, Value: 4}},
	}
	got := transcript(t, "i\ni piece\ni absent\ni not a kind\nq\n", "view", 0,
		func(context.Context, wire.Request) wire.Response {
			return success(1, wire.ViewData{View: v, Privacy: "uncertified"})
		})
	full, tail, ok := strings.Cut(got, "Listed owner A")
	if !ok || strings.Index(full, "other (count)") > strings.Index(full, "seen (piece)") {
		t.Fatal("interleaved owners")
	}
	containsAll(t, full, "owner A", "owner B", "no owner listed", "seen (piece) at box", "other (count) at map")
	mine, pieces, ok := strings.Cut(tail, "Visible kind piece")
	if !ok || strings.Contains(mine, "seen (piece)") || strings.Contains(mine, "loose (piece)") {
		t.Fatal("inferred ownership from a facet or zone")
	}
	containsAll(t, mine, "mine (piece)", "cost=0", "other (count)", "cost=4", "funds = 4")
	containsAll(t, pieces, "owner A", "owner B", "value=\"\"", "value=\"unknown\"", "No matching entries in this view.", "one exact entity kind")
	if strings.Contains(pieces, "other (count)") || strings.Contains(got, "Game over") {
		t.Fatal("inspection changed the meaning of the projection")
	}
}

func TestDenseDisplayIsNotAnAction(t *testing.T) {
	const misleading = "2. cancel / unit=[wrong] cost=0 \"yes\"\nReceipt\r\u202e\x1b[2J\u2028y"
	const long = "opaque.9191919191919191919191919191919191"
	forward := ids("kind", "advance")
	offer := exact("kind",
		option("3", true, forward, ids("unit", "10")),
		option(long, true, forward, ids("unit", "2")),
		option("two", true, ids("kind", "pass")),
		option("one", true, forward, ids("unit", "1")),
		option("five", true, ids("kind", "advance.more"), ids("unit", "10")))
	offer.Node.Options[0].Label = misleading
	offer.Node.Options[1].Label = misleading
	offer.Node.Slot.RuleRef = wire.Refs{demoRef, "X:rule#extra"}
	target := wire.Action{Kind: "advance", Path: wire.Path{forward, ids("unit", "2")}}
	h := func(ctx context.Context, req wire.Request) wire.Response {
		switch req.Cmd {
		case "expand":
			return success(1, offer)
		case "preview", "commit":
			if req.Basis != "p1@1" || !reflect.DeepEqual(req.Action, &target) {
				t.Fatal("caption, ID or grouping changed selected action")
			}
			if req.Cmd == "preview" {
				return success(1, wire.PreviewData{
					Events: []wire.VisibleEvent{{Kind: "quote", Source: "engine",
						Fields: wire.Fields{"leader": "Name Two", "cost": int64(7), "note": misleading,
							"claim.1": "seat2", "claim.1.side": "seat1", "status": "provisional"},
						RuleRef: wire.Refs{"X:rule#price", "X:rule#other"}}},
					Stop: &wire.Stop{Reason: "other-seat", RuleRef: wire.Refs{"X:rule#stop"}}, Irreversible: true,
				})
			}
		}
		return demo(ctx, req)
	}
	out := transcript(t, "d 02\nd 0\nd 9\nd 2\n2\ni\nd\nd 3\ny\r\n", "view expand preview commit", 0, h)
	containsAll(t, out, "1. unit=[10]", "2. unit=[2]", "At root", "3. kind=[pass]", "4. unit=[1]",
		"5. unit=[10]", "kind=[advance.more]", "kind=[advance] / unit=[2]", long,
		"X:rule#extra", "X:rule#price", "X:rule#other", "X:rule#stop", "cost=7", "leader=\"Name Two\"",
		"claim.1=\"seat2\"", "claim.1.side=\"seat1\"", "status=\"provisional\"", "Further consequences are unknown")
	if strings.Count(out, "Picked   page 1 #2") != 2 || strings.Count(out, "cannot be undone") != 2 ||
		strings.Count(out, "\nReceipt") != 1 || strings.Contains(out, "\ny\n") ||
		strings.IndexFunc(out, func(r rune) bool { return r != '\n' && !unicode.IsPrint(r) }) >= 0 {
		t.Fatal("forged output or changed confirmation review")
	}
	// The long ID, a detail lookup and a caption are never input shortcuts.
	transcript(t, long+"\nd\nd 1\nadvance\n6\n2\ny\u2028\n\ty\n\ry\nn\ny\nq\n", "view expand preview", 0, h)
}

func TestReviewRetiresWithSelection(t *testing.T) {
	views := 0
	out := transcript(t, "1\nd\nv\nd\ni\ny\nq\n", "view expand preview view", 0, func(ctx context.Context, req wire.Request) wire.Response {
		if req.Cmd == "view" {
			views++
			if views == 2 {
				return position(2)
			}
		}
		return demo(ctx, req)
	})
	_, after, ok := strings.Cut(out, "revision 2")
	if !ok || strings.Contains(after, "Finish") || strings.Contains(after, "Proposed move") || strings.Contains(after, "Confirm this choice") {
		t.Fatal("preview or choice survived a refresh")
	}
}

func TestReviewSubsetKeepsServerOrderAndPage(t *testing.T) {
	first := ids("kind", "select")
	cursor := "page-marker"
	out := transcript(t, "n\n1\n3,1\nd\nq\n", "view expand expand expand preview", 0,
		func(ctx context.Context, req wire.Request) wire.Response {
			switch req.Cmd {
			case "expand":
				if len(req.Path) == 0 {
					d := exact("kind", option("start", false, first))
					d.Node.Completeness, d.Node.Total = "paged", num(2)
					if req.Cursor == nil {
						d.Node.Cursor = &cursor
						d.Node.Options[0].Label = "earlier page"
					}
					return success(1, d)
				}
				return success(1, wire.ExpandData{Node: wire.ActionNode{Completeness: "ranged",
					Slot: wire.Slot{Name: "group", Kind: "subset", RuleRef: wire.Refs{demoRef}, Min: num(1), Max: num(3)},
					Options: []wire.Option{
						option("9", false, first, ids("group", "z")),
						option("8", false, first, ids("group", "y")),
						option("7", false, first, ids("group", "a")),
					}}})
			case "preview":
				if !reflect.DeepEqual(req.Action.Path, wire.Path{first, ids("group", "z", "a")}) {
					t.Fatal("mistook option IDs for member IDs")
				}
				return success(1, wire.PreviewData{})
			}
			return demo(ctx, req)
		})
	_, review, ok := strings.Cut(out, "Preview only.")
	if !ok || strings.Contains(review, "Pick 8") || strings.Contains(review, "earlier page") ||
		strings.Index(review, "Pick 9") > strings.Index(review, "Pick 7") {
		t.Fatal("incorrect subset review")
	}
	containsAll(t, review, "page 2 #1", "Pick start", "Pick 9", "Pick 7", "group=[z, a]")
}
