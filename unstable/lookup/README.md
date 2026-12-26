# Pinned rule lookup

Import `bge.invalid/engine/unstable/lookup` and `bge.invalid/engine/wire`. H selects a trusted
repository root and one admitted game per snapshot. The integration API is

```go
func Open(root, game, expectedPin string) (*Snapshot, error)
func (s *Snapshot) Pin() string
func (s *Snapshot) Rule(ref string) (wire.RuleData, *wire.Reject)
func (s *Snapshot) Grep(pattern string, regex bool) (wire.GrepData, *wire.Reject)
func (s *Snapshot) WhyRef(ref string) (wire.WhyData, *wire.Reject)
func (s *Snapshot) WhyEvent(event wire.StreamEvent, chain []wire.ChainStep) (wire.WhyData, *wire.Reject)
```

Use an empty expectedPin **only for trusted active catalog admission** after
`python -B rulesindex/build/verify.py` and the R gate. Retain Pin() with
the match. Reopen with that exact pin for a bound edition. On load failure
return `wire.Failure("RULES_PINNED")`, never fall back or echo diagnostics.
The pin is a canon-v1 digest of a map from input filename to bare SHA-256
of its exact bytes. Read `index.patch.yaml`, `manifest.json`, `entries.jsonl`
and `reviews.json` under `rulesindex/books/<GAME>/`, plus
`games/<game>/rulings-ledger.json`. Offline verification binds review
image digests to PDF pixels and checks execution of ruling tests. The loader
checks entry and review bindings, page digest consistency, references and
ledger shape. Serving never opens PDFs. A loaded snapshot is immutable,
safe for concurrent queries and independent of later disk edits.

Pass the decoded rule ref or grep string and Regex. Success has nil reject.
H supplies the envelope, including empty guidance and rev 0 for rule.
For why, authorize the seat first. Use WhyRef for a public explanation
with an empty chain. For eventId resolve the exact **seat-local** stream
event in that same confirmed observation and pass only its already projected
steps in application order. Never pass global events, private steps or state.
Use an identical miss for absent and invisible events. No event lookup,
chain inference or authorization happens inside this package.

## Resolution

- Game selection accepts upper or lower case. References are case-sensitive.
  Exact refs take precedence. Within a game, omit the game or edition,
  supply an anchor such as `13.2` or `#p10.battle-plan`, or use a unique
  page topic such as `battle-plan`. Ambiguity returns `UNKNOWN_REF` with
  sorted full commands in `Reject.Fix`. No prefix or number conversion.
- Grep tests title and text separately, including ledger metadata in the
  selected game. Literal matches are case-sensitive. Use Go regex `(?i)`
  for case folding. Invalid patterns give `USAGE`.
- Rule follows incoming amendments transitively and includes rulings
  affecting those entries. Authority ties sort by exact ref. Open rulings
  remain inspectable but never appear in effective refs or event explanations.
  Event and step refs must be exact. Invalid projections fail as a unit.
- Exact `BGE:wire#...` refs are available on every snapshot. For protocol
  shorthand or grep use game `BGE`, whose pin binds the registered metadata
  hashes. Protocol and ledger entries have empty page lists and a canon-v1
  digest computed with the hash field empty.

Run `go test -count=1 ./internal/lookup` from the repository root with the
three private indexes built. The package tests round-trip every book entry
and ruling through wire v1 and exercise drift on isolated in-memory copies.

To exercise additional indexed titles before table admission, build their
private entries and set `BGE_LOOKUP_EXTRA_GAMES` for the test process to a
space-separated list of book IDs. For example, after building HEG and NW,
run `go test -count=1 -v -run '^TestAdmittedBooks$' ./internal/lookup` with
that variable set to `HEG NW`. Each requires a reviewed index and ledger.
This checks lookup and wire compatibility only. It does not enable play.

DEMO uses the synthetic rule in DESIGN §3.6. Open with an empty pin for
active discovery or `demo-index-v1` for a bound snapshot. The single rule
`DEMO:rules#1` and protocol metadata have no physical pages. No PDF or
filesystem catalog is required for DEMO. For the F2 live fixture set
`BGE_CHECK_LOOKUP_ROOT` to an empty directory, `BGE_CHECK_LOOKUP_GAME` to
`DEMO`, `BGE_CHECK_LOOKUP_PIN` to the chosen pin, and
`BGE_CHECK_LOOKUP_EXPECT` to the absolute path of `testdata/demo.json` here.
Run `go test -count=1 -tags checks_live -run TestLiveLookupIntegration ./bench/checks/lookup`.
