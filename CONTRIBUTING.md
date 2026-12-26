# Contributing

Start with the [standalone checks](ci/README.md). Format Go changes with gofmt. Include the command, expected result, a failing counterexample and any platform limits in review notes.

## Changes to rules or helpers

Keep game concepts in rules. Use the public [author packages](docs/API.md). Keep deterministic code free of I/O, clocks, goroutines, mutable globals, floating point and ambient randomness. Sort map keys before traversing them. Use transaction draws. Copy shared backing storage before changing it. Record every authoritative transition in a fact.

Test from the rule or interface contract. For private information, compare two worlds with the same visible history. Demonstrate that the owner can tell them apart and that another seat cannot until disclosure. Include an illegal direct action, a preview stop, an exact retry, a conflicting retry and a restart. Have another reviewer check the intended visibility.

## Compatibility and sources

For a refactor, compare identical seeds, pins, configurations and command sequences. Check canonical responses, views, receipts, journal bytes, state hashes, replay digests and exit codes. Investigate any changed byte. Describe intentional behavior changes separately.

Keep the module standard-library only. Record the origin, revision, terms, changes and notices for any adapted material. Leave out private stores, publisher content and unverified data. Report sensitive issues [privately](SECURITY.md).
