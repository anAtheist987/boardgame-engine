# Provider v1

The engine starts a trusted rules executable. It owns the child's stdin
and stdout. Stderr is private and discarded. No transport authentication
or sandbox is implied. One child per factory serializes calls across matches.
Each match still requires its host lock. No match-local memory may survive
a call. Use only the supplied inputs, including draw for randomness. Never
base results on time, IO, framing IDs, scheduling or call history. Send
only typed arguments, never seeds, credentials, stores or journals.

## Go host integration

Import `bge.invalid/engine/provider/remote`. Set `remote.Spec`'s `Command` and
`Args`, match the child's `Versions` and `Privacy`, and leave `Versions.Config`
empty. `remote.Open(spec)` checks the handshake and keeps one shared child
for the lifetime of the factory and its engines. For explicit shutdown use
`f, closeChild, err := remote.OpenManaged(spec)`. Check `err` before using
`f`. After the last match call the idempotent `closeChild()` and check its error.

Only builds tagged `bge_test` expose `remote.OpenTest`. It has the same
lifetime as `Open`. Here `rules` aliases `bge.invalid/engine/game`.

```go
func OpenTest(spec Spec, sample func(json.RawMessage, string, [32]byte) (json.RawMessage, []string, error)) (rules.Factory, error)
```

Use `gametest.TestResample` only on a disposable match under its lock.
The Go callback receives detached canonical state, the protected observer's
seat ID and an independent seed. On success return canonical state, distinct
valid IDs of changed hidden partitions and nil error. With no alternative
return the same bytes, no IDs and nil error. Callback errors, invalid or
duplicate IDs, missing IDs for changed bytes, IDs for unchanged bytes, or
changes to the observer's view or decisions yield `PROVIDER_FAULT` without
applying the sample.

With `Open`, `OpenManaged` or `OpenTest(spec, nil)`, `gametest.TestStateHash`
still works but resampling returns `UNSUPPORTED`. Keep state and digests
private. The sampler and seed stay in Go. The child protocol is unchanged.

Run the probes from the engine module with
`go test -tags bge_test -count=1 -run TestProbe ./provider/remote`.

## Records

Write one UTF-8 JSON object then LF and flush. Limit 8 MiB excluding LF,
including all state and metadata. No BOM, CR, duplicate decoded keys, invalid
Unicode, unknown fields, or extra values. Names are case sensitive. All
fields required except slot. Use integers in [-9007199254740991,
9007199254740991] with no exponent, fraction or negative zero.

The engine writes canon-v1. A provider may vary spacing and key order
outside state. State is an opaque canon-v1 value sent by value. Sort
object keys by UTF-8 bytes, use no whitespace, escape only quote and
backslash with a backslash and U+0000..001F with lowercase \u00xx.
Null denotes zero only for read before genesis and the first reduce.
Only emit changes state. Never submit a state in read.

Requests carry {id,op,args}, callbacks {cb,parent,call,args}. Parent
must equal the outstanding setup or apply id, even after nested calls.
Never expose framing counters to game logic. Each id or cb counter
starts at 1 and advances by one independently per process, including
nested requests. Echo the outstanding id or cb. Success carries
{id,ok:true,ret} or {cb,ok:true,ret}. Failure has ok:false and exactly
one of the following.

- reject {code,slot?,ruleRef} for setup, apply or expand. Use public
  rejection and slot IDs and a nonempty list of distinct citations.
  Settlement-only denials fault.
- fault (nonempty private string) on an operation.
- stop:true on a draw, boundary or join callback in preview.
- stopped:true on the enclosing operation after stop.

## State machine

1. Engine sends hello first. After success it may send one operation at
   a time. End with bye and its reply. No other hello.
2. Provider replies once. Only during setup or apply may it first make
   zero or more synchronous callbacks. Never retain a transaction.
   Wait for each answer. After stop
   unwind immediately and send stopped as the only next record.
3. During emit the engine first sends one nested reduce with the same
   fact (canonical body, sorted audience). It then sends a nested redact
   per audience member in sorted order. Apply preview skips nonactors
   throughout the call. Setup has no actor and visits the full audience.
   For each non-null event immediately serve a nested allow for namespace
   event and that event's kind and fields. Each nested operation requires
   a single reply, no callbacks. Then the engine answers emit.
4. Any other sequence, framing or schema error, premature EOF, timeout
   (30 s per outer call by default), private fault or invalid state aborts
   the call. Kill and reap the process. Refuse registration or recovery,
   or return PROVIDER_FAULT. Never relay diagnostics or retry a write.
   Start and pin a fresh child on the next call. Replay folds journal
   facts through reduce and checks recorded outputs without setup, apply
   or expand. Also compare repeated fresh executions including denials,
   previews and draws. Replay alone cannot detect live-only divergence.

## Schemas

Names in braces are object keys. Use client wire v1 types for config,
path, nullable cursor, action, ActionNode, View (empty prompts), Stop and
VisibleEvent. Fields map IDs to string, integer or boolean. Fact is
{kind,ver,ruleRef,audience,body}, with positive version, ID array audience
and game-defined closed object body. Empty lists are []. Window is
{Join,Members,Passed,Winner,Sealed} with ordered ID lists and empty string
for no winner. Decision has string Key, Context and Join, arrays Tags and
RuleRef and nullable Window. Join is ordered, any or all.

```text
op and args                         ret
hello {}                            {version,versions,privacy,capabilities}
setup {config}                      {}
decisions {state,seat}              {decisions:[Decision]}
expand {state,seat,key,basis,path,cursor} ActionNode
apply {seat,key,action}             {}
reduce {state,fact}                 {state}
observe {state,seat}                View
status {state,seat}                 {Where,WaitingOn,Terminal,Amend,Shared}
redact {fact,seat}                  {event:VisibleEvent or null}
allow {namespace,kind,fields}       {allowed:boolean}
bye {}                              {}

call and args                       ret
read {}                             {state}
emit {fact}                         {}
draw {bound,ruleRef}                {value} in [0,bound)
boundary Stop                       {}
join {pass:boolean}                 Window
```

Status has two ID lists, two booleans and a shared context string, in
table order. Hello requires version 1 and exact registration pins as below
(empty config, populated per match by host), including privacy certified
or uncertified. Capabilities must be []. Reserved stateRef would replace
previously exchanged states with a SHA-256 digest of canonical bytes
scoped to this connection, never across restart. No references in v1.

## DEMO creation and finishing commit

Engine starts. Apply 7 previews and 14 settles. All records included.

```jsonl
{"args":{},"id":1,"op":"hello"}
{"id":1,"ok":true,"ret":{"capabilities":[],"privacy":"certified","version":1,"versions":{"canon":"canon-v1","config":"","data":"demo-data-v1","game":"DEMO","gameBuild":"demo-v1","index":"demo-index-v1","ledger":"demo-ledger-v1","providerBuild":"demo-provider-v1","rng":"rng-v1","storage":"storage-v1"}}}
{"args":{"config":{"scenario":"single","seats":["A"],"variants":{}}},"id":2,"op":"setup"}
{"args":{"fact":{"audience":[],"body":{},"kind":"genesis","ruleRef":["DEMO:rules#1"],"ver":1}},"call":"emit","cb":1,"parent":2}
{"args":{"fact":{"audience":[],"body":{},"kind":"genesis","ruleRef":["DEMO:rules#1"],"ver":1},"state":null},"id":3,"op":"reduce"}
{"id":3,"ok":true,"ret":{"state":{"position":"play","ver":1}}}
{"cb":1,"ok":true,"ret":{}}
{"id":2,"ok":true,"ret":{}}
{"args":{"seat":"A","state":{"position":"play","ver":1}},"id":4,"op":"status"}
{"id":4,"ok":true,"ret":{"Amend":false,"Shared":"","Terminal":false,"WaitingOn":[],"Where":["play"]}}
{"args":{"seat":"A","state":{"position":"play","ver":1}},"id":5,"op":"observe"}
{"id":5,"ok":true,"ret":{"entities":[],"panels":[],"prompts":[],"tracks":[],"zones":[]}}
{"args":{"seat":"A","state":{"position":"play","ver":1}},"id":6,"op":"decisions"}
{"id":6,"ok":true,"ret":{"decisions":[{"Context":"play","Join":"ordered","Key":"finish","RuleRef":["DEMO:rules#1"],"Tags":["forced"],"Window":null}]}}
{"args":{"action":{"kind":"finish","path":[{"ids":["finish"],"name":"kind"}]},"key":"finish","seat":"A"},"id":7,"op":"apply"}
{"args":{},"call":"read","cb":2,"parent":7}
{"cb":2,"ok":true,"ret":{"state":{"position":"play","ver":1}}}
{"args":{"fact":{"audience":["A"],"body":{},"kind":"ended","ruleRef":["DEMO:rules#1"],"ver":1}},"call":"emit","cb":3,"parent":7}
{"args":{"fact":{"audience":["A"],"body":{},"kind":"ended","ruleRef":["DEMO:rules#1"],"ver":1},"state":{"position":"play","ver":1}},"id":8,"op":"reduce"}
{"id":8,"ok":true,"ret":{"state":{"position":"terminal","ver":1}}}
{"args":{"fact":{"audience":["A"],"body":{},"kind":"ended","ruleRef":["DEMO:rules#1"],"ver":1},"seat":"A"},"id":9,"op":"redact"}
{"id":9,"ok":true,"ret":{"event":{"fields":{},"kind":"ended","ruleRef":["DEMO:rules#1"],"source":"engine"}}}
{"args":{"fields":{},"kind":"ended","namespace":"event"},"id":10,"op":"allow"}
{"id":10,"ok":true,"ret":{"allowed":true}}
{"cb":3,"ok":true,"ret":{}}
{"id":7,"ok":true,"ret":{}}
{"args":{"seat":"A","state":{"position":"terminal","ver":1}},"id":11,"op":"status"}
{"id":11,"ok":true,"ret":{"Amend":false,"Shared":"","Terminal":true,"WaitingOn":[],"Where":[]}}
{"args":{"seat":"A","state":{"position":"terminal","ver":1}},"id":12,"op":"observe"}
{"id":12,"ok":true,"ret":{"entities":[],"panels":[],"prompts":[],"tracks":[],"zones":[]}}
{"args":{"seat":"A","state":{"position":"terminal","ver":1}},"id":13,"op":"decisions"}
{"id":13,"ok":true,"ret":{"decisions":[]}}
{"args":{"action":{"kind":"finish","path":[{"ids":["finish"],"name":"kind"}]},"key":"finish","seat":"A"},"id":14,"op":"apply"}
{"args":{},"call":"read","cb":4,"parent":14}
{"cb":4,"ok":true,"ret":{"state":{"position":"play","ver":1}}}
{"args":{"fact":{"audience":["A"],"body":{},"kind":"ended","ruleRef":["DEMO:rules#1"],"ver":1}},"call":"emit","cb":5,"parent":14}
{"args":{"fact":{"audience":["A"],"body":{},"kind":"ended","ruleRef":["DEMO:rules#1"],"ver":1},"state":{"position":"play","ver":1}},"id":15,"op":"reduce"}
{"id":15,"ok":true,"ret":{"state":{"position":"terminal","ver":1}}}
{"args":{"fact":{"audience":["A"],"body":{},"kind":"ended","ruleRef":["DEMO:rules#1"],"ver":1},"seat":"A"},"id":16,"op":"redact"}
{"id":16,"ok":true,"ret":{"event":{"fields":{},"kind":"ended","ruleRef":["DEMO:rules#1"],"source":"engine"}}}
{"args":{"fields":{},"kind":"ended","namespace":"event"},"id":17,"op":"allow"}
{"id":17,"ok":true,"ret":{"allowed":true}}
{"cb":5,"ok":true,"ret":{}}
{"id":14,"ok":true,"ret":{}}
{"args":{"seat":"A","state":{"position":"terminal","ver":1}},"id":18,"op":"status"}
{"id":18,"ok":true,"ret":{"Amend":false,"Shared":"","Terminal":true,"WaitingOn":[],"Where":[]}}
{"args":{"seat":"A","state":{"position":"terminal","ver":1}},"id":19,"op":"observe"}
{"id":19,"ok":true,"ret":{"entities":[],"panels":[],"prompts":[],"tracks":[],"zones":[]}}
{"args":{"seat":"A","state":{"position":"terminal","ver":1}},"id":20,"op":"decisions"}
{"id":20,"ok":true,"ret":{"decisions":[]}}
{"args":{},"id":21,"op":"bye"}
{"id":21,"ok":true,"ret":{}}
```
