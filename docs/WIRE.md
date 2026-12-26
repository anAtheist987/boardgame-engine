# Drive a seat over v1

## Discover requests offline

Run `bge help --json` to list `commands`, the wire version and the input limit. Run `bge help view --json` for one command's `examples`, `run` invocation and `next` step. Write topics also supply `retry`. Help needs no binding. If your binary predates JSON help, use `bge view --help` and the packets below. For English text use `$env:BGE_LANG = 'en'` in PowerShell or `export BGE_LANG=en` in a POSIX shell.

In an authorized seat directory, use the operator's executable. With `bge` on PATH, `bge view -m m1 -s A --expand-first` asks for the view and opens the first page when there's one prompt. That shortcut wraps two replies. For a single v1 reply use `bge view --json-stdin` with one UTF-8 packet below on stdin. Change the command name to match each packet. No business flags. A seat name alone grants no access.

## Play DEMO from a fresh m1

Start the [operator](../README.md) and use its A binding **before** playing Finish. In the printed command replace `play -m m1 -s A` with `view --json-stdin`, keeping the directory change and executable. Supply the first packet on stdin and close input. Repeat with the matching command for each subsequent line. The last line simulates losing the previous reply.

```jsonl
{"v":1,"cmd":"view","match":"m1","seat":"A"}
{"v":1,"cmd":"expand","match":"m1","seat":"A","basis":"p1@1","path":[]}
{"v":1,"cmd":"preview","match":"m1","seat":"A","basis":"p1@1","action":{"kind":"finish","path":[{"name":"kind","ids":["finish"]}]}}
{"v":1,"cmd":"commit","match":"m1","seat":"A","basis":"p1@1","commandId":"demo_finish_0001","action":{"kind":"finish","path":[{"name":"kind","ids":["finish"]}]}}
{"v":1,"cmd":"commit","match":"m1","seat":"A","basis":"p1@1","commandId":"demo_finish_0001","action":{"kind":"finish","path":[{"name":"kind","ids":["finish"]}]}}
```

1. Check `ok` before reading `data`. Use `data.view.prompts`. Combine the selected prompt's `id` and decimal `ver` as `id@ver`. The basis is independent of the seat revision `rev`. With no prompt, stop at `now.where=["terminal"]`, otherwise wait or refresh.
2. Read `data.node`. For another page resend the **same** prefix and basis with the returned `cursor`. Replace the path with the chosen option's whole `path`. If `leaf` is true, build the action immediately using `path[0].ids[0]` as `kind`. Even a root option can contain several steps and have a digest ID. Expanding a complete path gives `ACTION_COMPLETE`. Only expand again for a non-leaf option. For a range supply a step with `name` and `number` respecting min, max and step.
3. Preview returns `data.events`, `data.stop` and `data.irreversible`. A stop hides the remaining effects. Get approval appropriate to the risk before committing. Preview reserves nothing.
4. Save the entire commit before sending. Expect `receipt.rev=2`. On transport loss or uncertain storage, regain authorized access and resend the identical packet. A recorded result comes back with `replayed:true` and the original receipt on success. Refresh the view after recovery. A recorded refusal may also replay. Changing input under that recorded match, seat and command ID gives `ID_REUSE`. Use a fresh ID for each new intent.

## Find a field or recover

In Go use `seat.RoundTrip(ctx, q)` for one bound call, or `seat.Dial(ctx)`, `conn.Do(ctx, q)` and `conn.Close()` for a sequence. Neither retries automatically. See `go doc ./seat.Conn`.

| Need | One call in the bound DEMO seat |
| --- | --- |
| Refresh after `STALE_BASIS` | `bge view -m m1 -s A` |
| Wait for change from revision 1 | `bge wait -m m1 -s A --after 1 --timeout 1000` |
| Read visible history after event 1 | `bge log -m m1 -s A --after 1 --limit 20` |
| Explain event 2 after Finish | `bge why -m m1 -s A --event 2` |
| Inspect an action command | `bge commit --help` |

Read `reject.code`, `slot`, `ruleRef` and `fix`. Seat CLI exits are 0 success, 1 internal failure, 2 rejection, 3 stale basis, 4 wrong authority and 5 usage. For a stale prompt rebuild from the latest menu. For wrong authority return to the operator. Never infer hidden state from a fault.

Go clients import `bge.invalid/engine/wire`. Use `wire.DecodeRequest` and `wire.DecodeResponse` for closed variants, `wire.Canonical` for bytes. From the module root `go doc ./kernel/wire.Request` expands the public alias. Browse [JSON keys and result types](../kernel/wire/types.go), [exact command field sets](../kernel/wire/request.go), [responses](../kernel/wire/response.go), [table fields](../kernel/wire/table.go) and [codes](../kernel/wire/errors.go). The [provider protocol](../provider/PROTOCOL.md) is a separate trusted interface.

- Requests are at most 1 MiB. Omit fields from other variants. Integers stay within ±(2⁵³−1).
- `wire.ValidID` accepts 1–96 ASCII letters, digits or underscores, also allowing `.:-` after the first character. `wire.ValidCommandID` accepts 16–64 ASCII letters, digits, underscores or hyphens.
- `wire.ValidRef` checks `GAME:source@edition#locator` with optional `@edition`. All parts use letters, digits, underscores or hyphens. The game starts with a letter. Other parts may also contain dots. Syntax alone doesn't install a book.
