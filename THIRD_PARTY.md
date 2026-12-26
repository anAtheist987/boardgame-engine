# Source inventory

This register covers the standalone source tree. [go.mod](go.mod) declares no dependency modules. A missing module dependency alone cannot establish authorship. The project itself is licensed under the [Apache License 2.0](LICENSE).

| Component | Version | License or terms | Use and changes |
| --- | --- | --- | --- |
| Go toolchain and standard library | Module language 1.24.0, compiler supplied by the developer | BSD-3-Clause and bundled notices | Standard imports and build tools, unmodified. Check the toolchain notices separately before distributing binaries. |
| Operating system APIs | Host versions | Platform terms | System calls for file durability, access controls, transport and process management. No platform libraries bundled. |
| Python 3 | Local interpreter | Python Software Foundation License and bundled notices | The [example provider](provider/examples/demo.py) uses the standard library. No interpreter bundled or modified. |
| Git | Local executable | GPL-2.0 | Used by remote jobs and local test fixtures. No executable or source bundled. |
| Shell, SSH and archive programs | Host versions | Terms of the installed tools | Optional remote execution and development commands. No copies distributed. |

## Source review

[Bounded traversal](kernel/actiontree/expand.go) was compared with the MIT-licensed llm-bg-arena design at revision `b4f74a0c187476454d3c1a9cf0cd2e4280369eb4`. It bounds pending branches and speculative probes independently. Review found no translated implementation. The revision identifies the comparison only.

The [Windows human binding](bgecmd/console/private_windows.go) adapts the [seat launcher's private directory setup](seat/launcher/private_windows.go). Both are first-party code. The generated Go forwarders and canonical encoders and the frozen differential test sources are also first-party material.

The example data includes the [DEMO recording](contracts/v1/fixtures/demo.json), [wire vectors](contracts/v1/vectors.json), [GUESS setup](docs/guess/config.json) and [lookup cases](unstable/lookup/testdata/demo.json). The two foreign rule requests use a synthetic namespace. No publisher books, artwork or private game registrations are included.

No external source adaptation was identified in the review. Check new code, data and applicable notices before any distribution. This inventory supplies no grant of rights.
