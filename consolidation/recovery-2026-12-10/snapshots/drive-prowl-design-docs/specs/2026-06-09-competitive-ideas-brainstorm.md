# Competitive ideas brainstorm (LOCAL ONLY, not pushed)

Studied GitNexus (knowledge-graph code intel + MCP) and OpenViking (context DB
for agents) to find ideas that make prowl-agent a must-have for AI-on-rice devs.

## What they do better / differently

GitNexus:
- One command (`analyze`) indexes + installs agent skills + registers editor
  hooks + writes AGENTS.md/CLAUDE.md.
- `setup` auto-detects editors and writes MCP config globally.
- Hooks: PreToolUse enriches the agent's searches with graph context; PostToolUse
  detects a stale index after commits and prompts reindex.
- Packaged agent skills per workflow (exploring, debugging, impact-analysis,
  refactoring, pr-review) so the agent knows WHEN to use the graph.
- Code clusters (group related files), Code Wiki (auto architecture overview).

OpenViking:
- Tiered context L0/L1/L2, loaded on demand -> fewer tokens.
- Directory + semantic recursive retrieval (positioning + meaning).
- Visualized retrieval trajectory (observable why-retrieved).
- Automatic session/long-term memory; self-evolving context.

## Ideas to grab (ranked) and decisions

ADOPT NOW (on-mission, deterministic, ricing-specific):
1. Rice overview/map (from Code Wiki): one tool/resource that returns the rice's
   structure at a glance - roles breakdown, entrypoints, clusters, color palette,
   keybind count, languages, top hotspots. The agent's ideal first call.
2. Clusters (from code clusters): connected-components over the resolved
   include/exec/resource graph -> named subsystems ("the waybar cluster"). A
   `clusters` tool; the agent grabs a whole subsystem at once.
3. Tiered detail (from L0/L1/L2): a `detail` = compact|full param on search tools
   so the agent pulls file:line lists first, snippets only when needed.
4. Agent playbook (from packaged skills): enrich the injected AGENTS.md with a
   concrete ricing workflow (which tool sequence for change-a-color, add-a-keybind,
   switch-a-bar, debug-a-config) so the agent actually uses prowl well.

DEFER (valuable, more surface/risk; note for later):
- `setup` global multi-editor config (Cursor/Windsurf/Zed/...). High adoption
  value but editor-format matrix + writes to global user files. Per-project init
  already covers the single-rice common case.
- Editor hooks (PreToolUse context injection, PostToolUse stale detection). Our
  fsnotify watcher already keeps the index fresh; hooks are editor-specific.
- Session/agent memory and retrieval-trajectory visualization: out of scope for a
  deterministic config-intel backend; that is the agent's job.
