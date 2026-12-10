import type { ProviderAdapterV2RuntimePolicy } from "@hyakki/provider-core/server/ProviderAdapter";

type Workspace = Pick<ProviderAdapterV2RuntimePolicy, "cwd" | "workspace">;
export type ProwlWorkspaceGuard = {
  readonly root?: string;
  readonly folders?: ReadonlyArray<{ readonly path: string; readonly name: string }>;
  readonly disabled: boolean;
};

/** Old shells can read later bootstrap files, so their allowed folders may only shrink. */
export function selectProwlWorkspace(
  previous: ProwlWorkspaceGuard,
  next: Workspace | undefined,
): { readonly guard: ProwlWorkspaceGuard; readonly workspace: Workspace } {
  if (previous.disabled || next === undefined) return { guard: previous, workspace: { cwd: null } };
  if (next.cwd === null)
    return { guard: { ...previous, disabled: true }, workspace: { cwd: null } };
  if (previous.root !== undefined && previous.root !== next.cwd)
    return { guard: { ...previous, disabled: true }, workspace: { cwd: null } };
  const unique = new Map<string, string>();
  unique.set(next.cwd, "project");
  for (const folder of next.workspace?.folders ?? []) {
    if (!unique.has(folder.path)) unique.set(folder.path, folder.name);
  }
  const current = [...unique.entries()]
    .filter(([path]) => path !== next.cwd)
    .map(([path, name]) => ({ path, name }));
  const allowed =
    previous.folders === undefined
      ? current
      : current.filter((folder) =>
          previous.folders!.some((old) => old.path === folder.path && old.name === folder.name),
        );
  const workspace =
    next.workspace === undefined
      ? next
      : {
          ...next,
          workspace: {
            ...next.workspace,
            folders: next.workspace.folders.filter(
              (folder) =>
                folder.path !== next.cwd &&
                allowed.some((entry) => entry.path === folder.path && entry.name === folder.name),
            ),
          },
        };
  return { guard: { root: next.cwd, folders: allowed, disabled: false }, workspace };
}
