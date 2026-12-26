# Go author guide

Run these lookups from the engine module. In your own module import `bge.invalid/engine/game`, `bge.invalid/engine/wire` and the other public packages below. Some types are aliases. The expanded declarations below are for reading only.

| Goal | One lookup |
| --- | --- |
| Choose callbacks | `go doc ./game.Spec` |
| See transaction methods | `go doc ./kernel/exec.Tx` |
| Declare typed facts | `go doc ./game.FactKind` |
| Build checked choices | `go doc ./game.Grammar` |
| Model simultaneous decisions | `go doc ./kernel.Decision` |
| Keep a private hand | `go doc ./toolkit/secret.Store` |
| Exercise the rules without a server | `go doc ./gametest.Match` |
| Fix the private random stream | `go doc ./gametest.Seed` |
| Register setups and a loader | `go doc ./plugin.Game` |
| Compose the terminal | `go doc ./bgecmd.Main` |
| Embed a trusted host | `go doc ./host.Operator` |
| Query an installed book | `go doc ./lookup.Snapshot` |
| Inspect request and result fields | [Wire guide](WIRE.md) |

## From setup to the next prompt

[Registration](guess/main.go) connects `game.Define` to `game.Bind`. Provide stable game, provider, data, index, ledger, storage, canonical and RNG versions. Leave the config digest to the engine. Start with `uncertified`. Return the factory from `plugin.Game.Load` and pass the registration to `bgecmd.Main`. A book admission and a game registration are separate.

1. [Setup](guess/rules.go) checks scenario, **ordered** seats and variants before drawing or emitting. Start at the zero state. Creation settles directly. Only `Emit` advances candidate state. Never retain `tx` or mutate inputs.
2. `Turn` exposes one public actor and location. Return nil for terminal. Supply a decision key, nonempty context, tags and citations. Use `strategic`, `operational` or `mechanical`, or `forced` alone. Change context when the meaning of the decision changes. Keep it stable across unrelated writes. The host issues prompts. For private timing, multiple decisions or windows, supply both `Decisions` and `Status` instead.
3. `Grammar.Next` receives a checked prefix. Start with a `kind` enum and extendible choices from `toolkit/actiontree`. Return `nil, nil` at a leaf. Reject cross-slot errors with citations. The grammar checks direct submissions before `Apply`. With custom `Expand` you must validate the complete action yourself. Keep ordering deterministic.
4. In `Apply` deny illegal moves with `game.Reject` while the reason is knowable to the actor. Emit at least one fact on success. Commit runs a speculative pass then settles again from the confirmed position. The host checks the prefix and syncs a private record before publication. A denial after crossing a boundary is a provider fault.

## Stop before the operation

Preview returns only the actor's visible prefix and the first stop. **Return the boundary error immediately.** Settlement crosses that boundary and continues. Include citations at every stop, even after a previous one.

| Operation | What to call in Apply |
| --- | --- |
| Give the next sole ordered prompt to a different seat | `if err := tx.Boundary(wire.Stop{Reason:"other-seat", RuleRef:refs()}); err != nil { return err }` before emitting the handoff |
| Consult a hidden value or even test its existence | `if err := tx.Boundary(wire.Stop{Reason:"hidden", RuleRef:refs()}); err != nil { return err }` before the check |
| Draw uniformly from 0 through n−1 | `v, err := tx.Draw(n, refs())` supplies the random stop and draw trace. Propagate errors immediately. Never set `random` manually. |

The ordered check applies when the acting seat owns the sole ordered decision before the move and another seat owns the sole ordered decision afterward. A hidden stop or draw alone cannot satisfy it. Ending play or retaining the same actor needs no handoff. Window actions use `tx.Join(pass)`. For an all-member seal, `Join(false)` stops before inspecting readiness, including on the last seal.

## Keep the two projections separate

- `Observe(state, viewer)` builds today's board. `Redact(fact, viewer)` selects fields visible at emission. A later reveal must never rewrite old history. An empty audience produces no provider event, though a changed prompt can still cause a generic `changed` notice. Shapes allow exact fields for an event, entity or panel. Visibility is your responsibility. Use `Allow` instead for cross-field checks.
- For fixed citations and recipients, set `FactKind.Refs`. Omit `Seen` and `Show` to keep a fact internal. In [GUESS](guess/rules.go) the pick stays private. The guess names both seats in `Seen` and its `Show(body, seat)` returns only the result. Return nil to suppress an event for that seat. A nonempty `Seen` requires `Show` and vice versa.
- Pass the declarations to `game.FactHandlers[state]` and assign both callbacks in [Spec](guess/main.go). They check the kind, version, exact body, citations and audience before dispatch. Invalid declarations yield nil callbacks and `Define` rejects the spec. Check transition legality and redundant values in each fact's `Reduce`.
- When citations or recipients vary, use `Envelope` in place of `Refs`, `Seen` and `Show`. Use `game.Facts` for reduction and write your own `Redact`. The engine verifies the envelope against the pre-state during reduction, then calls `Redact` for recipients using the checked fact. Never reconstruct the pre-state from today's board.
- `Store.Lookup(viewer, key)` returns authorized information. For settlement reads use `store.Read(tx.Boundary, refs(), key)`, which crosses the hidden boundary itself. A codec must restore all authoritative data even between transaction reads. `game.Plain` needs exported typed fields. With `game.Snapshot` pack `Store.Encode()` as `json.RawMessage`, restore with `secret.Decode` and check versions and invariants. Exercise `game.CheckCodec` with every seat and a fact batch per successful write starting at genesis.
- [TestDuel](guess/rules_test.go) changes the private mark, verifies the owner sees the difference and compares the other seat's view, log, choices, rejection and preview. Test both legitimate disclosure and non-disclosure. Keep counts, prompt timing, labels, errors and citations independent of information the viewer lacks.

## Compare two hidden deals

[TestHiddenDeals](guess/deal_test.go) replaces A's choice with a setup draw. Start a fresh match for each seed with `m := gametest.New(t, f, config(), gametest.Seed([32]byte{byte(i)}))`. The default seed is all zeroes. Keep the factory, match ID, roster and actions fixed. Different seeds can yield the same deal. Require a change in A's private panel while B's own information and public history stay fixed. Compare B's canonical view, log, expansion and preview before disclosure. Fail the test if no contrasting pair was found.

The same file demonstrates `game.CheckCodec`, a rejected setup and tampered facts. For the latest successful write use `j := m.Journal()` then `j.Events(j.Len()-1, seat)` after checking `j.Len() > 0`. Journal step indices start at zero for creation. Seat revisions and event IDs are different counters.

## Types that matter at the boundary

- `tx.Draw` returns `(wire.Nat, error)`. The first value is an alias for `int64`. For a small bounded roll use `int(v) + 1` after checking the error.
- `wire.Reject.Slot` is a pointer. In `Next` declare `slot := "count"` and return `nil, &wire.Reject{Code:"ILLEGAL_PATH", Slot:&slot, RuleRef:refs()}`. In `Apply`, `game.Reject` takes a string.
- Check `opt.Leaf` before calling `m.Expand` again. A flattened root choice can already include both kind and count. Expanding its full path can fail the test with `ACTION_COMPLETE`. Use `m.Do` for expected denials.
- A shape requires every declared field unless it has `Optional: true`. Omit an absent optional field entirely. A present field always runs its validator. Extra fields fail too. For example, `game.Field{Name:"winner", Optional:true, Check:game.OneOf("A","B")}` permits no winner yet.
- For a numeric field, emit `wire.Int(2)` and use `game.Field{Name:"count", Check:func(v wire.Scalar) bool { n, ok := v.(wire.Int); return ok && n >= 1 && n <= 2 }}`. The predicate sees the actual Go value. Keep the type consistent. For a flag use a `bool` assertion.

## Diagnose a failure

If the operator fails to start on Unix, set `TMPDIR` to a short, absolute directory private to you and rerun the command so the local socket path fits.

For `USAGE` check [the exact config and roster](FIRST_GAME.md). For `PROVIDER_FAULT` inspect `fault, ok := m.LastFault()` immediately after `m.Do(q)` in a private `gametest` reproduction. Check method and seat, then boundary order, fact headers, projection schemas and snapshot round trips. Keep detail private. For recovery use `m.Restart()` and retry the [same packet](WIRE.md). The in-memory harness models principal requests. Test grants, storage failures and real waits at the host.
