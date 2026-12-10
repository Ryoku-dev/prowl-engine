import * as NodeAssert from "node:assert/strict";
import * as NodeTest from "node:test";
import {
  addedLineIssues,
  commentDensityIssue,
  matchesUpstreamBaseline,
  makeInheritedBaseline,
  goFormattingIssues,
  indexedProvenance,
  messageIssues,
} from "./policy.mjs";

NodeTest.test("unchanged inherited comments survive a mechanical identifier rename", () => {
  const before = "// Why this invariant exists.\nexport const oldName = 1;\n";
  const after = "// Why this invariant exists.\nexport const newName = 1;\n";
  NodeAssert.equal(commentDensityIssue("existing.ts", after, before), undefined);
});

NodeTest.test("an inherited violation does not permit new comment-heavy code", () => {
  const before = "// An existing invariant.\nexport const value = 1;\n";
  const after = before + "// Another comment.\nexport const next = 2;\n";
  NodeAssert.match(commentDensityIssue("existing.ts", after, before), /maximum is 10%/);
});

NodeTest.test("replacing inherited comments does not grandfather new text", () => {
  const before = "// An inherited invariant.\nexport const value = 1;\n";
  const after = "// A newly written explanation.\nexport const value = 1;\n";
  NodeAssert.match(commentDensityIssue("existing.ts", after, before), /maximum is 10%/);
});

NodeTest.test("unchanged inline comments survive code edits", () => {
  const before = "export const oldName = 1; // An invariant.\n";
  const after = "export const newName = 2; // An invariant.\n";
  NodeAssert.equal(commentDensityIssue("existing.ts", after, before), undefined);
});

NodeTest.test("duplicating an inherited comment counts as new commentary", () => {
  const before = "// An invariant.\nexport const value = 1;\n";
  NodeAssert.match(commentDensityIssue("existing.ts", before + before, before), /maximum is 10%/);
});

NodeTest.test("new files and previously compliant files keep the comment limit", () => {
  const after = "// A comment.\nexport const value = 1;\n";
  NodeAssert.match(commentDensityIssue("new.ts", after), /maximum is 10%/);
  NodeAssert.match(
    commentDensityIssue("existing.ts", after, "export const value = 1;\n"),
    /maximum is 10%/,
  );
});

NodeTest.test("commit message attribution checks remain active", () => {
  NodeAssert.equal(messageIssues("fix: use the selected repository").length, 0);
  NodeAssert.equal(
    messageIssues("fix: use the selected repository\n\nCo-authored-by: someone").length,
    1,
  );
});

NodeTest.test("deleting code never requires deleting an inherited comment", () => {
  const before = "// An invariant.\n" + "run();\n".repeat(9);
  const after = "// An invariant.\n" + "run();\n".repeat(8);
  NodeAssert.equal(commentDensityIssue("existing.ts", after, before), undefined);
});

NodeTest.test(
  "mechanical edits do not introduce unchanged inherited punctuation or fixture text",
  () => {
    const dash = String.fromCodePoint(0x2014);
    const diff = `diff --git a/old b/new\n--- a/old\n+++ b/new\n@@ -1 +1 @@\n-old name ${dash} existing text\n+new name ${dash} existing text\n`;
    NodeAssert.deepEqual(addedLineIssues(diff), []);
  },
);

NodeTest.test("new punctuation and attribution are still rejected in added lines", () => {
  const dash = String.fromCodePoint(0x2014);
  const diff = `diff --git a/file b/file\n--- a/file\n+++ b/file\n@@ -0,0 +1,2 @@\n+New text ${dash} more text\n+Co-authored-by: someone\n`;
  NodeAssert.equal(addedLineIssues(diff).length, 2);
});

NodeTest.test("upstream exemptions require both the recorded path and exact blob", () => {
  const baseline = { "packages/prowl-engine/tokenizer.json": "abc" };
  NodeAssert.equal(
    matchesUpstreamBaseline("packages/prowl-engine/tokenizer.json", "abc", baseline),
    true,
  );
  NodeAssert.equal(
    matchesUpstreamBaseline("packages/prowl-engine/tokenizer.json", "def", baseline),
    false,
  );
  NodeAssert.equal(matchesUpstreamBaseline("other/tokenizer.json", "abc", baseline), false);
  const dash = String.fromCodePoint(0x2014);
  const diff = `diff --git a/packages/prowl-engine/tokenizer.json b/packages/prowl-engine/tokenizer.json\n--- /dev/null\n+++ b/packages/prowl-engine/tokenizer.json\n@@ -0,0 +1 @@\n+Inherited ${dash} content\n`;
  NodeAssert.deepEqual(
    addedLineIssues(diff, new Set(["packages/prowl-engine/tokenizer.json"])),
    [],
  );
  NodeAssert.equal(addedLineIssues(diff).length, 1);
});

NodeTest.test(
  "modified upstream text preserves only exact inherited comments and flagged lines",
  () => {
    const dash = String.fromCodePoint(0x2014);
    const path = "packages/prowl-engine/example.go";
    const before = `// Existing ${dash} rationale.\npackage example\n`;
    const baseline = makeInheritedBaseline(path, before);
    NodeAssert.equal(commentDensityIssue(path, before, undefined, baseline), undefined);
    NodeAssert.match(
      commentDensityIssue(path, before + "// New comment.\n", undefined, baseline),
      /maximum is 10%/,
    );
    const diff = `diff --git a/${path} b/${path}\n--- /dev/null\n+++ b/${path}\n@@ -0,0 +1 @@\n+// Existing ${dash} rationale.\n`;
    NodeAssert.deepEqual(addedLineIssues(diff, new Set(), { [path]: baseline }), []);
    NodeAssert.equal(
      addedLineIssues(diff.replace("Existing", "New"), new Set(), { [path]: baseline }).length,
      1,
    );
  },
);

NodeTest.test("staged Go formatting checks bytes and exempts only pinned generated content", () => {
  const path = "packages/prowl-engine/example.go",
    bytes = Buffer.from("package example\nfunc f( ){ }\n");
  const entries = [{ file: path, blob: "edited", bytes }];
  NodeAssert.match(goFormattingIssues(entries, { [path]: "pinned" })[0], /gofmt/);
  NodeAssert.deepEqual(
    goFormattingIssues([{ file: path, blob: "pinned", bytes }], { [path]: "pinned" }),
    [],
  );
  NodeAssert.deepEqual(
    goFormattingIssues([{ file: "other/example.go", blob: "edited", bytes }], {}),
    [],
  );
});

NodeTest.test("required Go build constraints do not count as authored comments", () => {
  NodeAssert.equal(
    commentDensityIssue("platform.go", "//go:build linux\n\npackage example\n"),
    undefined,
  );
});

NodeTest.test("provenance is read from the index and fails closed when absent", () => {
  const index = new Map([[".vite-hooks/prowl-upstream-blobs.json", "staged-blob"]]);
  const read = (ids) =>
    new Map(ids.map((id) => [id, Buffer.from('{"blobs":{"upstream":"staged"}}')]));
  NodeAssert.deepEqual(indexedProvenance(index, read), { blobs: { upstream: "staged" } });
  NodeAssert.throws(() => indexedProvenance(new Map(), read), /must be present/);
  NodeAssert.throws(() => indexedProvenance(index, () => new Map()), /unavailable/);
});
