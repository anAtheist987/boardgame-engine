package client

// TurnHelp is the whole manual for a model seat's ordinary loop.
const TurnHelp = `Usage
  bge turn -m MATCH -s SEAT [do N | show N | more | find WORD... | board [WORD]
            | rules R2 | report | note TEXT | note drop N]
           [--wait SECONDS] [--full]

One call per decision, for an agent holding a seat.
  turn          wait for your next decision. Prints what changed since your
                last call, the decision, its rules and numbered options.
  turn do N     write option N, then wait and print the next decision.
  turn show N   open a branch or preview an action without writing.
  turn more     list further options.
  turn find W   list options that have every word given, for example
                turn find "4 regular" arrakeen. Quote a phrase.
  turn board W  print visible rows including zones matching W (all without W).
  turn rules R2 print the references saved for this seat as R2.
  turn report   where you stand, and your notes. Also printed by itself
                at your first decision in each phase.
  turn note T   keep a private note: your plan, promises, what you believe.
                Update it when a phase starts. "note drop N" removes one.

An option followed by "->" already shows its effect. "then unknown" means
the outcome depends on chance, hidden cards or another player. An option
without "->" is written only if its preview is final and can be undone.
Otherwise do N prints the effect and you repeat it to accept.
First contact shows up to five recent events. Later calls show changes.
After losing your context use --full for the board and current rule references.
It waits up to 600 seconds, so let the call run. Do not poll.
On OUTCOME_UNKNOWN run bge turn. It resends only the original write.
Look up any printed rule with bge rule GAME REF.
`
