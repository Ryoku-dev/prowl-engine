# Prowl Engine

**Find the code behind a question, see what depends on it, and give your coding agent the relevant lines.**

Prowl is a local search and navigation tool for developers, editors and coding agents. Ask where checkout rounds tax, for example, and you can go from a search result to the calculation, its callers and the test worth running. Each step points back to source you can inspect.

[Install](#install) · [Try an example](#follow-a-change-from-question-to-test) · [Connect an agent](#connect-an-agent-or-editor) · [Privacy](#what-stays-on-your-machine) · [Releases](https://github.com/neur0map/prowl-engine/releases)

## Start in a project

Run these commands from a Git repository or a folder with a supported project manifest.

```sh
prowl overview
prowl search "where are request timeouts handled?"
prowl context search "where are request timeouts handled?" --response-bytes 8192
```

The first command maps the project. The second combines text matches with similarity in meaning. The third collects relevant excerpts and file locations in a reply capped at 8,192 bytes. Change the question to match your project.

The first code query builds a local index. Later queries refresh changed files. The bundled [Potion Code model](https://huggingface.co/minishlab/potion-code-16M) runs inside Prowl, so local search works offline without an API key or a background service. Use `prowl init` for optional integration setup. A folder without a recognizable project marker can be attached with `prowl brain projects attach .`.

## Install

**Linux and macOS** · x86-64 and ARM64

```sh
curl -fsSL https://raw.githubusercontent.com/neur0map/prowl-engine/main/install.sh -o install-prowl.sh
sh install-prowl.sh
export PATH="$HOME/.local/bin:$PATH"
prowl --version
```

**Windows** · x64, in PowerShell

```powershell
Invoke-WebRequest https://raw.githubusercontent.com/neur0map/prowl-engine/main/install.ps1 -OutFile install-prowl.ps1
.\install-prowl.ps1
$env:Path = "$HOME\.local\bin;$env:Path"
prowl --version
```

The [shell installer](install.sh) and [PowerShell installer](install.ps1) verify the stable download against its SHA-256 checksum and install into `.local/bin` under your home folder. Add that folder to your permanent `PATH` for future shells. Use `prowl update` for a standalone installation. If another app or package manager supplied Prowl, update through it.

## Follow a change from question to test

Someone reports that a cart total is off by a cent. You want to know whether tax is rounded once for the whole order or separately for each item.

<details>
<summary>Try it in a temporary copy of the included TypeScript example</summary>

On Linux or macOS, run this in a fresh shell. The example has its own project manifest. Prowl can inspect it without Node or any project dependencies.

```sh
cd "$(mktemp -d)"
git clone --depth 1 https://github.com/neur0map/prowl-engine.git
cp -R prowl-engine/testdata/workbench/ts-checkout checkout
cd checkout
```

</details>

| Question | Command | What you find |
| --- | --- | --- |
| Where is tax calculated? | `prowl search "where is tax rounded"` | [The checkout module](testdata/workbench/ts-checkout/src/checkout.ts) and its test. |
| What does the calculation do? | `prowl def checkout` | [Lines 9 to 13](testdata/workbench/ts-checkout/src/checkout.ts#L9-L13) multiply the subtotal by the tax rate, then round once. |
| Who calls it? | `prowl references checkout` | [A call on line 7](testdata/workbench/ts-checkout/src/checkout.test.ts#L7) with two items and a 10% tax rate. |
| What depends on the cart? | `prowl impact src/cart.ts` | The checkout module imports it directly. |
| Which test should I run? | `prowl tests src/checkout.ts` | [The checkout test](testdata/workbench/ts-checkout/src/checkout.test.ts) checks the subtotal, tax and total. |

There is a gap in that test. Two items at 500 cents each produce an even 100 cents of tax. Try two items at 5 cents each instead. At 10%, rounding the order gives **1 cent** of tax. Rounding each item first would give **2 cents**. That is a useful regression case to add.

References and test suggestions come from static analysis. Aliases, dynamic calls and repeated names can obscure a match. When a name is ambiguous, use `prowl find subtotalCents` and pass the function's numeric ID to `prowl def`.

## What else can I do?

| Your goal | Start with | What it gives you |
| --- | --- | --- |
| Join an unfamiliar project | `prowl orient` or `prowl graph` | Related groups of files, entry points and an interactive dependency map. |
| Read one part of a large file | `prowl outline src/cart.ts` then `prowl peek src/cart.ts:7-9` | Signatures and line ranges, followed by just the selected source. |
| Understand a change | `prowl git status`, `prowl changed`, `prowl review plan` | [Git state](docs/GIT.md), likely affected files and a [review plan](docs/REVIEW.md) split into manageable pieces. |
| Resume earlier work | `prowl brain recall "checkout"` | [Project memory](docs/KNOWLEDGE.md), including relevant observations and notes. Reviewed project guidance is managed separately with `prowl knowledge`. |
| Reuse a long build log | `prowl artifacts ingest < build.log` then `prowl artifacts search "error"` | A private, expiring copy of output you supplied on standard input, searchable without rerunning the build. |
| Look beyond the project | `prowl capabilities search "remote repository"` | Commands for [inspecting a pinned revision](docs/AGENT_INTELLIGENCE.md), searching docs, fetching pages and inspecting an isolated browser. |
| Check context size | `prowl status` or `prowl bench` | [Estimates](docs/TOKENS.md) comparing compact answers with reading the cited files. Actual provider usage depends on the agent and model. |

Run `prowl --help` to browse commands. Add `--format human` for terminal reading, `--json` for scripts or `--format markdown` for reports.

## Connect an agent or editor

- **Coding agents** can run `prowl agent boot` to see available tools and scoped memory before reading source. Use `prowl context search` for one question or `prowl batch` to share a [response budget](docs/CONTEXT.md) across several.
- **MCP clients** can start `prowl serve --mcp-surface core` over standard input and output. Set the working directory to your project. A typical client configuration looks like this.

```json
{
  "mcpServers": {
    "prowl": {
      "command": "prowl",
      "args": ["serve", "--mcp-surface", "core"]
    }
  }
}
```

- **Editors** can launch `prowl lsp` as a language server for source navigation.
- **Agent skills** are available for Claude, OMP, Pi, Hermes, OpenClaw and Prowl Legacy. Run `prowl skills` to preview destinations and choose whether to install. For a single client, use `prowl skills --clients omp`.

## What stays on your machine?

Prowl stores source indexes locally and keeps a separate index for each Git worktree. Local memory is enabled by default. Sharing reusable observations across projects is off by default. Optional web searches, remote repositories, external helpers and extra model downloads involve separate choices.

- Inspect what Prowl knows with `prowl brain status`, `prowl brain projects` and `prowl brain policy`.
- Set `PROWL_LEARNING=off` before running Prowl to disable automatic learning and recall. Existing data remains until you explicitly remove it.
- See [storage, privacy and deletion](docs/KNOWLEDGE.md#privacy-and-opt-out) before retaining sensitive tool output, exporting notes or connecting an Obsidian vault.

## Build from source

Install Go 1.26.4 or later and a C toolchain. From the repository root, build with SQLite full-text search enabled.

```sh
CGO_ENABLED=1 go build -tags sqlite_fts5 -o prowl ./cmd/prowl
./prowl --version
```

[Architecture](docs/ARCHITECTURE.md) · [Contributing](CONTRIBUTING.md) · [Release channels](docs/VERSIONING.md) · [Reference sources](consolidation/README.md) · [MIT license](LICENSE) · [Third-party notices](NOTICE.md)
