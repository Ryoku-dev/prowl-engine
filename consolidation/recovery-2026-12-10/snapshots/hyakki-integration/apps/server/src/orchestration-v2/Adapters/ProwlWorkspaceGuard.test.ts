import { describe, expect, it } from "vite-plus/test";
import { selectProwlWorkspace } from "./ProwlWorkspaceGuard.ts";

describe("sandbox workspace turn isolation", () => {
  it("preserves common folders across workspace changes without granting an old shell new folders", () => {
    const docs = { name: "docs", path: "/docs", isGitRepository: false };
    const lib = { name: "lib", path: "/lib", isGitRepository: false };
    const added = { name: "new", path: "/new", isGitRepository: false };
    const a = { cwd: "/a", workspace: { folders: [docs, lib], extraRoots: ["/docs", "/lib"] } };
    const initial = selectProwlWorkspace({ disabled: false }, a);
    expect(initial.workspace).toEqual(a);
    const same = selectProwlWorkspace(initial.guard, {
      ...a,
      workspace: { ...a.workspace, folders: [lib, docs] },
    });
    expect(same.workspace.workspace?.folders).toEqual([lib, docs]);
    const unknown = selectProwlWorkspace(same.guard, undefined);
    expect(unknown.workspace.cwd).toBeNull();
    expect(selectProwlWorkspace(unknown.guard, a).workspace).toEqual(a);
    const removed = selectProwlWorkspace(same.guard, { cwd: null });
    expect(removed).toMatchObject({ guard: { disabled: true }, workspace: { cwd: null } });
    expect(selectProwlWorkspace(removed.guard, a).workspace.cwd).toBeNull();
    const initiallyRemoved = selectProwlWorkspace({ disabled: false }, { cwd: null });
    expect(selectProwlWorkspace(initiallyRemoved.guard, a).workspace.cwd).toBeNull();
    const changed = selectProwlWorkspace(same.guard, {
      ...a,
      workspace: { ...a.workspace, folders: [docs, added] },
    });
    expect(changed.workspace.workspace?.folders).toEqual([docs]);
    expect(changed.guard.disabled).toBe(false);
    const readded = selectProwlWorkspace(changed.guard, a);
    expect(readded.workspace.workspace?.folders).toEqual([docs]);
    const otherRoot = selectProwlWorkspace(readded.guard, { ...a, cwd: "/b" });
    expect(otherRoot).toMatchObject({ guard: { disabled: true }, workspace: { cwd: null } });
    expect(selectProwlWorkspace(otherRoot.guard, a)).toMatchObject({
      guard: { disabled: true },
      workspace: { cwd: null },
    });
  });
});
