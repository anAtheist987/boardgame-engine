// Package draft implements private, independently versioned sheets. Keep one
// Sheet per binding. The game owns collection order, readiness, and publication.
//
// In a Provider, pass the owner's current View.Basis to Check after K has
// authorized the prompt. This private draft version is independent of K's
// prompt ID. Include it in the owner's decision context. Emit a private
// change fact and fold with Reduce. See emitEdit in example_test.go and
// the two-seat Provider in provider_test.go. Embed Sheet.Encode output as
// json.RawMessage in the private state codec. Direct JSON of Sheet omits
// its private fields.
package draft

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"bge.invalid/engine/kernel/wire"
	"bge.invalid/engine/toolkit/im"
	"bge.invalid/engine/toolkit/secret"
)

// Item retains just the slots after kind and itemId. Part is assigned by
// trusted game code and names the unit of disclosure within a sheet.
type Item struct {
	ID    wire.ID   `json:"id"`
	Part  wire.ID   `json:"part"`
	Slots wire.Path `json:"slots"`
}

// Rules must depend only on public and owner information. Entry validates
// one new item and returns its partition. Remove can veto deleting an
// existing item. Joint must check the whole sheet against current context,
// including resource limits, conflicts and any invalidated entries.
type Rules struct {
	RuleRef wire.Refs
	Entry   func(id wire.ID, slots wire.Path) (part wire.ID, reject *wire.Reject)
	Remove  func(Item) *wire.Reject
	Joint   func([]Item) *wire.Reject
}

// Sheet is immutable. Neither the private edit history nor the owner's item
// IDs are part of a disclosure.
type Sheet struct {
	owner, prompt wire.ID
	version       wire.Pos
	items         im.Vec[row]
	used          im.Vec[wire.ID]
	sealed        bool
	published     bool
	parts         secret.Store
}

// New starts an empty draft at a newly issued, seat-local basis.
func New(owner wire.ID, basis string) (Sheet, error) {
	if !wire.ValidID(owner) || !wire.ValidBasis(basis) {
		return Sheet{}, errors.New("invalid draft binding")
	}
	prompt, version, _ := strings.Cut(basis, "@")
	n, _ := strconv.ParseInt(version, 10, 64)
	return Sheet{owner: owner, prompt: prompt, version: n}, nil
}

// View is the owner's detached ordered sheet. A sealed basis is closed.
type View struct {
	Basis  string
	Sealed bool
	Items  []Item
}

func (s Sheet) basis() string { return s.prompt + "@" + strconv.FormatInt(s.version, 10) }

func clonePath(path wire.Path) wire.Path {
	out := make(wire.Path, len(path))
	for i, step := range path {
		step.IDs = slices.Clone(step.IDs)
		if step.Number != nil {
			v := *step.Number
			step.Number = &v
		}
		out[i] = step
	}
	return out
}

// In a valid slot exactly one of IDs and Number is present. Empty IDs
// must thaw as a non-nil slice so that omitzero preserves that distinction.
type slot struct {
	name   wire.ID
	ids    im.Vec[wire.ID]
	number im.Opt[wire.Int]
}
type row struct {
	id, part wire.ID
	slots    im.Vec[slot]
}

func storeRow(item Item) row {
	slots := make([]slot, len(item.Slots))
	for i, step := range item.Slots {
		slots[i].name = step.Name
		if step.Number != nil {
			slots[i].number = im.Some(*step.Number)
		} else {
			slots[i].ids = im.VecFrom(step.IDs)
		}
	}
	return row{item.ID, item.Part, im.VecFrom(slots)}
}

func (r row) item() Item {
	path := make(wire.Path, r.slots.Len())
	for i, x := range r.slots.All() {
		path[i].Name = x.name
		if n, ok := x.number.Get(); ok {
			path[i].Number = &n
		} else {
			path[i].IDs = x.ids.Slice()
		}
	}
	return Item{r.id, r.part, path}
}

func (s Sheet) rows() []Item {
	items := make([]Item, s.items.Len())
	for i, r := range s.items.All() {
		items[i] = r.item()
	}
	return items
}

func (s Sheet) hasUsed(id wire.ID) bool {
	return s.used.Index(func(x wire.ID) bool { return x == id }) >= 0
}

func (s Sheet) index(id wire.ID) int {
	return s.items.Index(func(r row) bool { return r.id == id })
}

// Observe makes foreign and unbound sheets indistinguishable.
func (s Sheet) Observe(seat wire.ID) (View, bool) {
	if seat == "" || seat != s.owner {
		return View{}, false
	}
	return View{s.basis(), s.sealed, s.rows()}, true
}

// Reopen is a game operation for public context changes before resolution.
// Keep the owner's rows and used IDs, invalidate the old basis, and require
// a new joint check at seal. The game must issue the updated prompt to the
// owner. A disclosure cannot be reversed by reopening a draft.
func (s Sheet) Reopen(owner wire.ID) (Sheet, error) {
	if owner == "" || owner != s.owner || s.published || s.version == wire.MaxInt {
		return s, errors.New("draft cannot reopen")
	}
	s.version++
	s.sealed = false
	s.parts = secret.Store{}
	return s, nil
}

func single(step wire.Step, name string) bool {
	return step.Name == name && step.Number == nil && len(step.IDs) == 1 && wire.ValidID(step.IDs[0])
}

func validSlots(slots wire.Path) bool {
	for _, step := range slots {
		if !wire.ValidID(step.Name) || (step.Number == nil) == (step.IDs == nil) {
			return false
		}
		if step.Number != nil && (*step.Number < -wire.MaxInt || *step.Number > wire.MaxInt) {
			return false
		}
		seen := make(map[string]bool, len(step.IDs))
		for _, id := range step.IDs {
			if !wire.ValidID(id) || seen[id] {
				return false
			}
			seen[id] = true
		}
	}
	return true
}

func (r Rules) invalid(slot string) *wire.Reject {
	return &wire.Reject{Code: "ILLEGAL_DRAFT", RuleRef: slices.Clone(r.RuleRef), Slot: &slot, Message: "Choose a valid draft operation.", Fix: []string{}}
}

// Apply is the in-memory composition of Check and Reduce. On any rejection,
// boundary stop, or fault the original sheet is returned. In a Provider use
// Check then tx.Emit and advance the sheet only inside Provider.Reduce.
func (s Sheet) Apply(seat wire.ID, basis string, a wire.Action, r Rules, b secret.Boundary) (Sheet, *wire.Reject, error) {
	c, reject, err := s.Check(seat, basis, a, r, b)
	if reject != nil || err != nil {
		return s, reject, err
	}
	next, err := s.Reduce(c)
	return next, nil, err
}

// Check validates a preview or commit and prepares the private fact body.
// For an exec "all" decision, use the decision's RuleRef in r. Supply a
// callback that calls tx.Join(false) and returns its error unchanged. Join
// performs the other-seat stop itself. Do not call tx.Boundary or join again.
// Only a valid seal invokes the callback. Persist its returned window with
// the sealed change in one private fact. Edits leave the window untouched.
func (s Sheet) Check(seat wire.ID, basis string, a wire.Action, r Rules, b secret.Boundary) (Change, *wire.Reject, error) {
	var zero Change
	if seat == "" || seat != s.owner || !wire.ValidBasis(basis) || !strings.HasPrefix(basis, s.prompt+"@") {
		return zero, wire.Failure("NOT_YOURS").Reject, nil
	}
	if basis != s.basis() || s.sealed {
		return zero, wire.Failure("STALE_BASIS").Reject, nil
	}
	if len(r.RuleRef) == 0 {
		return zero, nil, errors.New("missing draft rule")
	}
	for i, ref := range r.RuleRef {
		if !wire.ValidRef(ref) || slices.Contains(r.RuleRef[:i], ref) {
			return zero, nil, errors.New("invalid draft rule")
		}
	}
	p := a.Path
	if len(p) == 0 || !single(p[0], "kind") || p[0].IDs[0] != a.Kind {
		return zero, r.invalid("kind"), nil
	}
	c := Change{Owner: seat, Basis: basis}
	switch a.Kind {
	case "draft.seal":
		if len(p) != 1 {
			return zero, r.invalid("kind"), nil
		}
		if r.Joint == nil {
			return zero, nil, errors.New("missing joint validation")
		}
		if reject := r.Joint(s.rows()); reject != nil {
			return zero, reject, nil
		}
		if err := b.Cross("other-seat", r.RuleRef); err != nil {
			return zero, nil, err
		}
		c.Sealed = true
		return c, nil, nil
	case "draft.add", "draft.remove":
		if len(p) < 2 || !single(p[1], "itemId") {
			return zero, r.invalid("itemId"), nil
		}
	default:
		return zero, r.invalid("kind"), nil
	}
	if s.version == wire.MaxInt {
		return zero, nil, errors.New("draft version exhausted")
	}
	id := p[1].IDs[0]
	if a.Kind == "draft.add" {
		if s.hasUsed(id) || !validSlots(p[2:]) {
			return zero, r.invalid("itemId"), nil
		}
		if r.Entry == nil {
			return zero, nil, errors.New("missing entry validation")
		}
		part, reject := r.Entry(id, clonePath(p[2:]))
		if reject != nil {
			return zero, reject, nil
		}
		if !wire.ValidID(part) {
			return zero, nil, errors.New("invalid draft partition")
		}
		c.Added = &Item{id, part, clonePath(p[2:])}
	} else {
		i := s.index(id)
		if i < 0 || len(p) != 2 {
			return zero, r.invalid("itemId"), nil
		}
		if r.Remove != nil {
			row := s.items.At(i).item()
			if reject := r.Remove(row); reject != nil {
				return zero, reject, nil
			}
		}
		c.Removed = id
	}
	return c, nil, nil
}

// Reveal shares exactly one sealed partition with the listed recipients.
// Check the game's public release condition before calling. Even a missing
// partition or an unsealed sheet reaches the hidden stop before lookup.
func (s Sheet) Reveal(b secret.Boundary, refs wire.Refs, part wire.ID, to []wire.ID) (Sheet, error) {
	parts, err := s.parts.Reveal(b, refs, func() []secret.Grant {
		return []secret.Grant{{Key: secret.Key{Owner: s.owner, ID: part}, To: to}}
	})
	if err != nil {
		return s, err
	}
	s.parts = parts
	s.published = true
	return s, nil
}

// ObservePart projects just the selected slots in original relative order.
// A missing or unauthorized partition always yields an empty list.
func (s Sheet) ObservePart(seat, part wire.ID) []wire.Path {
	out := []wire.Path{}
	if _, ok := s.parts.Lookup(seat, secret.Key{Owner: s.owner, ID: part}); !ok {
		return out
	}
	for _, row := range s.items.All() {
		if row.part == part {
			out = append(out, row.item().Slots)
		}
	}
	return out
}
