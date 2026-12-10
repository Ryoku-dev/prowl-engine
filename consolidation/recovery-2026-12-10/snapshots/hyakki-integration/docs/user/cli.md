# CLI reference (`hyakki`)

The `hyakki` command runs and manages Hyakki servers, background services, remote access, threads, workflows, and diagnostics. Run `hyakki --help` or `hyakki <command> --help` for full flags.

See [Install Hyakki](./install.md#command-line) for installation (`curl -fsSL https://raw.githubusercontent.com/Ryoku-dev/hyakki/main/scripts/install.sh | sh`, `irm https://raw.githubusercontent.com/Ryoku-dev/hyakki/main/scripts/install.ps1 | iex`).

## Running and connecting

| Command                          | Description                                                                                                  |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| `hyakki [path]` / `hyakki start` | Start a foreground server and open the web app (optionally in a project directory).                          |
| `hyakki serve`                   | Start the server without opening a browser (`--lan`, `--tailscale-serve`, `--host`, `--port`, `--base-dir`). |
| `hyakki app [path]`              | Open a directory as a project/thread in the running desktop app.                                             |
| `hyakki up`                      | Interactive setup for LAN remote access plus the background service (`--lan`, `--no-lan`, `--yes`).          |
| `hyakki status`                  | Show how other devices can reach this host (`--json`).                                                       |
| `hyakki pair`                    | Generate a one-time pairing URL / QR code (`--tailscale`, `--scope <scope>`).                                |

## Background service and updates

| Command                               | Description                                                                                                                                         |
| ------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| `hyakki service`                      | Manage the background service (`install`, `status`, `restart`, `uninstall`, `protect [--undo]`). See [Background service](./background-service.md). |
| `hyakki update [version]`             | Update `hyakki` and the service (`--channel nightly`, `--allow-downgrade`, `--yes`).                                                                |
| `hyakki install` / `hyakki uninstall` | Install or remove the `hyakki` launcher and background service (keeps `~/.hyakki/userdata`).                                                        |

## Threads, projects, and workflows

| Command           | Description                                                                                                                                                                                                       |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `hyakki thread`   | Script threads on the host (`start`, `send`, `show`, `list`; supports `--wait`, `--json`, `--worktree`, `--provider`, `--model`, `--option`). See [Host scripts](./outside-agents.md#host-scripts-hyakki-thread). |
| `hyakki project`  | Manage projects on the host (e.g. `hyakki project add <path> --track <folder>`).                                                                                                                                  |
| `hyakki workflow` | Start and steer durable workflows (`start`, `list`, `show`, `resume`, `cancel`, `questions`, `signal`, `withdraw`, `hooks`, `store`). See [Workflows](./workflows.md).                                            |

## Code intelligence

Hyakki indexes the current thread's project or worktree when code intelligence is first used. From a thread's terminal, run `hyakki code search "how is authentication checked"`, `hyakki code find ValidateToken`, or `hyakki code context "how does login work"`. Run `hyakki code changed` to see the current workspace changes and their indexed dependents, or `hyakki code wip` to inspect unfinished markers in changed files. For references, pass `--limit` to choose a page size. To continue, pass the returned `next_cursor` as `--cursor` when available; otherwise pass both `next_offset` as `--offset` and `generation` as `--generation`. If the index changes and the continuation is no longer valid, restart from the first page. Use `hyakki code --help` for file outlines, references, callers, impact, and other operations. Use `hyakki code folders` to list the folders available to the thread, then pass `--folder <name-or-path>` to search a tracked folder. Outside a thread, pass `--thread <thread-id>` to the operation.

Run `hyakki code doctor` for structural health findings from the index, including dependency cycles and possible masked credentials. It uses Hyakki's default checks and does not replace tests, linters, or builds.

For a structured code review, start with `hyakki code review-guide`. You can plan a review of the workspace, one commit, or a branch range. Plans and review units cover the selected project folder.

The index stays on the host and refreshes when files change. In a large project the first query waits for the code index, then semantic search fills in as it keeps being used; results are available meanwhile. The bundled Code Potion model runs locally, so semantic search does not need a model service or a Prowl installation. Existing `.prowl/knowledge` documents can appear in context results; use `hyakki code knowledge-list` and `hyakki code knowledge-show <id-or-path>` to inspect them, or `hyakki code knowledge-lint` to check their health. If paths overlap, use the ID from the list. Use `hyakki code knowledge-proposals` and `hyakki code knowledge-proposal-show <id>` to inspect existing proposals and their diffs. Hyakki reads those existing documents and proposals without changing them.

To preserve a decision or project insight in Hyakki, run `hyakki code knowledge-guide`. It explains how to propose a Markdown note, review its diff, and accept or reject the reviewed version. Hyakki stores these notes in its managed state for the selected project folder; it does not modify existing `.prowl/knowledge` files.

## Environments, auth, themes, and policy

| Command              | Description                                                                                                                               |
| -------------------- | ----------------------------------------------------------------------------------------------------------------------------------------- |
| `hyakki environment` | Link or manage peer environments (`hyakki environment link <addr> --pairing-code <code> --access <mode>`, `--from <file>`).               |
| `hyakki auth`        | Manage pairing codes and sessions (`pairing create`, `session list/revoke/issue`).                                                        |
| `hyakki theme`       | Manage server-published themes (`set <id>`, `clear`, `show`). See [Appearance](./appearance.md#environment-themes).                       |
| `hyakki policy`      | Validate, inspect, and generate MDM/GPO templates for [managed policies](./managed-policy.md) (`check`, `show`, `settings`, `templates`). |

## Diagnostics and maintenance

| Command                | Description                                                                                                |
| ---------------------- | ---------------------------------------------------------------------------------------------------------- |
| `hyakki doctor`        | Inspect database size and reclaim disk space (`--dry-run`, `--fix`).                                       |
| `hyakki browser setup` | One-time Linux host setup (AppArmor sandbox profile, libraries, fonts) for the headless preview browser.   |
| `hyakki trace summary` | Summarize local server trace latency and errors (`--since 30m`, `--limit 50`).                             |
| `hyakki triage`        | Launch Claude Code, Codex, or Antigravity in your terminal with the Hyakki triage playbook.                |
| `hyakki feedback`      | Send or inspect agent feedback reports (`list [--json]`, `--kind`, `--subject`, `--expected`, `--actual`). |
