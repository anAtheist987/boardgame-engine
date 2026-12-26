# Playing from a seat terminal

For a private game in this window, run `bge start demo`. Repeat to resume.

To host DEMO for another shell, run this command in a private directory
outside Git. Only single-seat DEMO can omit `--config`.

```text
bge operator --store demo-store -m m1 --game DEMO --human A
```

Keep the operator running. Paste the entire printed command into a second
unbound shell on this machine. Use PowerShell on Windows. The command
opens your seat directory and starts play. If already in that directory,
you can also use these commands with your assigned match and seat.

```text
bge play --help
bge play -m m1 -s A
```

The relay address comes from `.bge-seat` in the current directory or
`BGE_ENDPOINT`. If both are present they must agree. Play pins that address
for the whole session. Start a new session to change seats. Move selection
uses only the current seat's view, offered controls and expansions. No
action files or command IDs are needed. Use uncertified positions only for
isolated testing or explicit cooperative demos.
For a mixed roster see the [operator guide](../../bgecmd/console/README.md).

## Display language

Use `bge lang` to check the current display language, `bge lang zh` to save Chinese or `bge lang en` to save English. The choice lives in `~/.bge/lang`. For one command use `--lang`, or set `BGE_LANG` for the shell. These take precedence over the saved choice. Otherwise the CLI follows the Windows UI language or the first nonempty `LC_ALL`, `LC_MESSAGES` or `LANG` value. Chinese regional tags select Chinese. Other system languages fall back to English. Rulebooks keep their original words.

The plain screen uses the resolved language in `client.Output.Lang`. A title's starter receives this value as `en` or `zh`. The reviewed dictionaries stay separate from the drafts in `messages/new_keys.json`. Machine output ignores the saved and system preferences.

## First move

Choose a numbered answer. When there is only one decision it opens
automatically. Enter `b` to return to the previous list. Use `d` for the
current position, latest result and technical details, or `d 2` for option
2 on this page. Only `y` or `yes` at confirmation submits the move.
The preview identifies irreversible steps and any point beyond which
the result is unknown.

For an open DEMO match the following lines read the rule, preview Finish,
read the rule again and confirm.

```text
r
1
r
y
```

DEMO announces the result. At a private table, type `d` to see the receipt.
The first choice after a private trial is **Play again**. The old log
remains available until the new trial starts. Use `why 2` for event 2
even if you have since taken that move back. Type `l 0` for the log.
If offered, choose **Undo the last move** to preview undo. A single
target opens immediately. Confirm with `y` or go back with `n`.

## Key map

| Input | Effect |
| --- | --- |
| `?`, `help`, `+` | Show the main keys or use `+` for more. |
| `1`, `2`, … | Choose a numbered prompt, control or option on the current page. |
| `i`, `i KIND` | Inspect pieces owned by your seat or all visible entries of an exact kind, plus tracks. Location and ownership are separate. |
| `d`, `d 2` | Inspect every option on this page or just number 2. At confirmation `d` repeats the exact preview. |
| `p`, `next` | Load the next page when offered. The old `n` also works outside confirmation. |
| `b`, `back` | Back up one page or slot, or leave confirmation. |
| `c`, `cancel`, `取消` | Discard the choice and show the prompt and control list. |
| `u`, `a` | Open undo or amend if offered. Draft add, remove and seal appear as ordinary choices. |
| Integer, e.g. `-2` | At an integer slot, enter a displayed value aligned to the step from the minimum. |
| `3 1`, `1,3`, `none` | At a subset slot, enter distinct option numbers. The client sends one step in server order. Use `none` when zero is allowed. |
| `r`, `r DEMO:rules#1` | Read the current citation or an exact reference. A failed lookup leaves the choice and citation intact unless access is denied. |
| `l`, `l 0`, `why 2` | Read the next log page, restart after event 0, or explain a visible event by ID. |
| `w`, `w 2.5` | Wait up to 1.5 seconds by default, then refresh. Accepts 0.001 to 60 seconds. The single-player trial returns immediately. |
| `v`, `refresh` | Read a fresh view and discard the current choice. |
| `y`, `n` at confirmation | Submit the previewed choice or go back. |
| `retry` | After an uncertain write, resend only the identical request on the original binding. |
| `q`, EOF | Quit. An incomplete final line never confirms. |

An empty prompt list can mean waiting. Only the exact terminal location
means game over. A stale basis invalidates the choice and refreshes the
view. A replay also fetches a fresh view. A superseded preview cannot
authorize another choice.

`i` and `d` are local reads of this session's current projection. Neither
refreshes, selects, changes the citation or writes. Use `v` for a new view.
Input containing control characters is refused. LF and CRLF end a line.

After `OUTCOME_UNKNOWN`, the move may already be committed. New choices
are blocked. Enter `retry` to resend the exact same request. Quitting,
cancellation or losing access discards the in-memory retry. Reconnect
and check `view` and `log` before making another move.

Embedders own the input stream. Cancellation returns control while
a blocked reader may still need its owner to close it.

## One-shot reports and checks

```text
bge view -m m1 -s A --human
bge log -m m1 -s A --after 0 --human
bge why -m m1 -s A --event 2 --human
bge rule DEMO DEMO:rules#1 --human
bge table -m m1 -s A status --human
bge doctor --human
```

Pipe output for unchanged v1 JSON. Use `--json` for client guidance in empty fix lists. `bge pilot --human` requires a
delegate relay and the same match and seat flags. It reports the public
stop reason and confirmed count. Run `bge help developers` for all command forms.

From the repository root, run the component tests and vet.

```powershell
$env:GOMAXPROCS = '4'
go test -count=1 ./engine/unstable/client
go vet ./engine/unstable/client
```

The scripted transcripts in [play_test.go](play_test.go) use test doubles
and a disposable local relay. Run `go test -count=1 -v -run 'Play|Stale|Terminal' ./engine/unstable/client`
to exercise input, navigation, rejection, recovery and binding behavior.
[render_test.go](render_test.go) checks the typed reports and terminal
escaping.
