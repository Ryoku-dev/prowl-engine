export const KNOWLEDGE_GUIDE = `# Hyakki code knowledge

Capture short, evidence-backed project decisions, concepts, and traps that will matter to later work. Do not record routine steps or transient task state.

Use the same Hyakki code launcher described by your runtime instructions. Outside a sandbox, new proposals use Hyakki's managed project state; existing project-local proposals can also be reviewed and decided. In a sandbox, proposals and accepted notes use the selected project's .prowl directory and writes require a writable workspace. Windows sandbox knowledge writes are unavailable.

1. Write OKF Markdown to a regular file, with front matter containing type (Decision, Concept, Claim, or Playbook) and title. Anchor claims to source when possible.
2. Run code knowledge-propose --file <file> --target <relative-path>. Inspect the returned diff, proposal ID, and version. A proposal does not change accepted knowledge.
3. Review the diff and evidence. Run code knowledge-decide <id> --action accept --version <reviewed-version> --idempotency-key <unique-key>, or use --action reject. Never accept unreviewed or stale content. If the version changed, inspect the proposal again.
4. Use code knowledge-list, knowledge-show <id-or-path>, knowledge-proposals, knowledge-proposal-show <id>, and knowledge-lint to inspect knowledge. Context may cite accepted notes; use knowledge-show to read the full note.
`;
