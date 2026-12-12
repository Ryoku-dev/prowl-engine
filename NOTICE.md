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

## ExploreRepo

The Git object, delta, pack and pkt-line primitives in internal/remotegit are
adapted from ExploreRepo, https://github.com/autowert66/explorerepo,
revision 295cb7d17c14cb95121bf7c41b415a757de88aa8.

MIT License

Copyright (c) 2026 autowert66

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
