# Third-Party Notices

## mermaidtext

GoHand adapted the Go renderer, tests and fixtures from
[spacedock-dev/mermaidtext at a6b0c76](https://github.com/spacedock-dev/mermaidtext/tree/a6b0c7657b947cbd8361ca3b8f0be4302bb5dc12)
under the Apache License 2.0 (see `LICENSE` in this directory). GoHand renamed
the package and removed framed source fallbacks: the terminal already owns the
original Markdown. The renderer returns no drawing on failure.

## xAI Grok Build — terminal Mermaid renderer

This module is a Go port of the terminal Mermaid renderer from xAI's
`grok-build` repository. The port is derived from this exact revision:

- **Copyright notice (as in the upstream LICENSE):** Copyright 2023-2026 SpaceXAI
- **Repository:** https://github.com/xai-org/grok-build
- **Commit:** `b189869b7755d2b482969acf6c92da3ecfeffd36`
- **Source file:** `crates/codegen/xai-grok-markdown/src/mermaid.rs`
- **License:** Apache License 2.0
  (https://github.com/xai-org/grok-build/blob/b189869b7755d2b482969acf6c92da3ecfeffd36/LICENSE)

The Rust source is not required to build GoHand. References in the Go files to
`PORTING.md` refer to the [original porting notes](https://github.com/spacedock-dev/mermaidtext/blob/a6b0c7657b947cbd8361ca3b8f0be4302bb5dc12/PORTING.md).

## unicode-width (Rust crate)

The display-width tables and string-width state machine in `width.go` and
`width_tables.go` are derived from the `unicode-width` crate, the exact
version pinned by grok-build's Cargo.lock at the commit above:

- **Repository:** https://github.com/unicode-rs/unicode-width
- **Version:** 0.2.0 (crates.io)
- **Copyright notice (as in the crate's COPYRIGHT file):** Copyright 2012-2015
  The Rust Project Developers
- **License:** Apache License 2.0 OR MIT, at your option
  (https://github.com/unicode-rs/unicode-width/blob/master/COPYRIGHT)

This module redistributes the derivation under Apache License 2.0. The
parity dumps in `testdata/unicode-width-0.2.0/` are generated from that
crate version by `testdata/unicode-width-0.2.0/oracle/gen.sh`, and
`width_tables.go` is generated from the dumps by `gen_width_tables.go`.
