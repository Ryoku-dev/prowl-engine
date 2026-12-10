# Notices and attributions

Prowl Engine is derived from Prowl's code-intelligence engine, originally
published at https://github.com/neur0map/prowl. Original copyright and MIT
license terms remain in LICENSE.

The in-process semantic embedder bundles the model2vec `potion-code-16M` model
and tokenizer. It uses WordPiece tokenization and static embedding lookup.
Source: https://huggingface.co/minishlab/potion-code-16M.

SQLite, sqlite-vec, Tree-sitter grammars, and the Go modules listed in go.mod
remain subject to their upstream licenses. Recovered reference sources retain
their own applicable source notices and third-party licenses.

The portable skills integrate code-intelligence commands with coding harnesses,
including Oh My Pi: https://github.com/can1357/oh-my-pi.

The Unicode 9 normalization implementation under internal/embed/unicode9 is
derived from golang.org/x/text/unicode/norm and retains its BSD license in that
directory. Its original Go Authors copyright notices remain in the sources.

The vendored Swift grammar and binding under third_party/swift retain their MIT
license and original Maxim Sukharev and Alex Ungur notices.

Optional Potion Base and Potion Retrieval companions are MIT-licensed upstream
Model2Vec artifacts. They are not downloaded or bundled by default; the catalog
records their source revisions, file hashes, and license URLs.
