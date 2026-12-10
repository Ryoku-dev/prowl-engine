# Notices and attributions

Prowl is released under the MIT License (see [LICENSE](LICENSE)). It builds on,
ports from, and integrates with several open-source projects. This file records
the attributions those projects deserve; the in-source comments point here.
This copy originated from [neur0map/prowl](https://github.com/neur0map/prowl)
at commit `5ba05eb922ff023e3cbc2b9a3768829179bca980` and includes Hyakki
integration changes.

## Code Potion model

The bundled quantized `potion-code-16M` model and tokenizer are derived from
[minishlab/potion-code-16M](https://huggingface.co/minishlab/potion-code-16M),
which its publisher identifies as MIT licensed.

## Swift parser

The bundled Swift parser is based on `go-sitter-forest/swift` v1.9.5, with a
Windows portability fix. Its MIT license is included as `LICENSE.swift-parser`.

## Go build constraint solver

The Go build constraint resolver uses Gini v1.0.4, Copyright (c) 2016–2019
Scott Cotton. Its MIT license is included as `LICENSE.gini`.

## Tokenizer Unicode categories

The tokenizer uses category tables from `unicode_categories` 0.1.1, Copyright
(c) 2015 The unicode-categories Developers. Its MIT license is included as
`LICENSE.unicode-categories`.

The tokenizer also includes the Unicode 9 normalization tables and code from
`golang.org/x/text` v0.21.0. Its BSD license and patent grant are included as
`LICENSE.unicode-normalization` and `PATENTS.unicode-normalization`.

---

Each upstream project remains under its own license and copyright. Nothing here
supersedes those terms; this file only records the attribution Prowl owes them.
