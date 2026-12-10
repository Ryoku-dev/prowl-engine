import * as NodeChildProcess from "node:child_process";
import * as NodeCrypto from "node:crypto";
import * as NodeFS from "node:fs";
import * as NodeOS from "node:os";
import * as NodePath from "node:path";
import * as NodeURL from "node:url";

const dash = "\u2014";
const codeFile =
  /(?:\.(?:[cm]?[jt]sx?|css|scss|go|rs|c|cpp|h|hpp|java|kt|swift|qml|lua|py|sh|bash|zsh|fish|ps1|html|vue|svelte|rb|toml|ya?ml)|(?:^|\/)Dockerfile)$/i;
const slashCode = /\.(?:[cm]?[jt]sx?|css|scss|go|rs|c|cpp|h|hpp|java|kt|swift|qml|vue|svelte)$/i;
const hashCode = /(?:\.(?:py|sh|bash|zsh|fish|ps1|rb|toml|ya?ml)|(?:^|\/)Dockerfile)$/i;
const markup = /\.(?:html|vue|svelte)$/i;
const aiName =
  /\b(?:openai|anthropic|chatgpt|claude(?:\s+code)?|codex|copilot|gemini|cursor|oh[ -]my[ -]pi|omp|gpt(?:-[\w.]+)?|pi coding agent|opencode|aider|windsurf|devin)\b/i;
const credit =
  /(?:\b(?:authored|written|generated|assisted|created|built|modified|implemented|powered)\s+(?:by|with|using)\b|^\s*(?:ai|assistant|agent|harness)\s*:)/i;
const trailer = /^\s*(?:co-authored-by|generated-with|assisted-by|ai-assisted-by)\s*:/i;

const hasAttribution = (line) =>
  trailer.test(line) ||
  (credit.test(line) && (aiName.test(line) || /\b(?:pi|ai|assistant|agent|harness)\b/i.test(line)));

export function messageIssues(text) {
  const lines = text.split(/\r?\n/).filter((line) => !line.trimStart().startsWith("#"));
  return [
    ...(lines.some((line) => line.includes(dash))
      ? ["Commit messages cannot contain em dashes."]
      : []),
    ...(lines.some(hasAttribution)
      ? ["Commit messages cannot contain authorship or AI attribution trailers."]
      : []),
  ];
}

function commentStats(path, text) {
  const slash = slashCode.test(path);
  const hash = hashCode.test(path) || /(?:^|\/)\.(?:vite-hooks|githooks)\//.test(path);
  const html = markup.test(path);
  const lua = path.endsWith(".lua");
  const lines = text.split(/\r?\n/);
  let end = "";
  let nonblank = 0;
  const commentLines = [];
  for (const [index, source] of lines.entries()) {
    const line = source.trim();
    if (!line || (index === 0 && line.startsWith("#!"))) continue;
    if (path.endsWith(".go") && /^\/\/(?:go:build| \+build)\b/.test(line)) continue;
    nonblank += 1;
    let counted = Boolean(end);
    const fragments = [];
    let quote = "";
    for (let i = 0; i < line.length; i += 1) {
      if (end) {
        const close = line.indexOf(end, i);
        if (close < 0) {
          fragments.push(line.slice(i));
          break;
        }
        fragments.push(line.slice(i, close + end.length));
        i = close + end.length - 1;
        end = "";
        continue;
      }
      const char = line[i];
      if (quote) {
        if (char === "\\") i += 1;
        else if (char === quote) quote = "";
        continue;
      }
      const blocks = [
        [slash, "/*", "*/"],
        [html, "<!--", "-->"],
        [lua, "--[[", "]]"],
        [path.endsWith(".ps1"), "<#", "#>"],
      ];
      const block = blocks.find(([enabled, start]) => enabled && line.startsWith(start, i));
      if (block) {
        counted = true;
        fragments.push(block[1]);
        end = block[2];
        i += block[1].length - 1;
      } else if (
        (slash && line.startsWith("//", i)) ||
        (lua && line.startsWith("--", i)) ||
        (hash && char === "#" && (i === 0 || /\s/.test(line[i - 1])))
      ) {
        counted = true;
        fragments.push(line.slice(i));
        break;
      } else if (char === '"' || char === "'" || char === "`") {
        quote = char;
      }
    }
    if (counted) commentLines.push(fragments.join(""));
  }
  return { commentLines, nonblank };
}

const hashLine = (line) => NodeCrypto.createHash("sha256").update(line).digest("hex");

export function makeInheritedBaseline(path, text) {
  const { commentLines, nonblank } = commentStats(path, text);
  return {
    nonblank,
    comments: commentLines.map(hashLine),
    flaggedLines: text
      .split(/\r?\n/)
      .filter((line) => line.includes(dash) || hasAttribution(line))
      .map(hashLine),
  };
}

export function commentCounts(path, text) {
  const { commentLines, nonblank } = commentStats(path, text);
  return { comments: commentLines.length, nonblank };
}

export function commentDensityIssue(path, text, previousText, previousBaseline) {
  const current = commentCounts(path, text);
  if (current.comments * 10 <= current.nonblank) return;
  if (previousBaseline !== undefined && previousText === undefined) {
    const inherited = new Map();
    for (const hash of previousBaseline.comments)
      inherited.set(hash, (inherited.get(hash) ?? 0) + 1);
    let addedComments = 0;
    for (const line of commentStats(path, text).commentLines) {
      const hash = hashLine(line);
      const remaining = inherited.get(hash) ?? 0;
      if (remaining > 0) inherited.set(hash, remaining - 1);
      else addedComments += 1;
    }
    const addedLines = Math.max(0, current.nonblank - previousBaseline.nonblank);
    if (
      addedComments === 0 ||
      (previousBaseline.comments.length * 10 > previousBaseline.nonblank &&
        addedComments * 10 <= addedLines)
    )
      return;
  }
  if (previousText !== undefined) {
    const previous = commentCounts(path, previousText);
    const inherited = new Map();
    for (const line of commentStats(path, previousText).commentLines)
      inherited.set(line, (inherited.get(line) ?? 0) + 1);
    let addedComments = 0;
    for (const line of commentStats(path, text).commentLines) {
      const remaining = inherited.get(line) ?? 0;
      if (remaining > 0) inherited.set(line, remaining - 1);
      else addedComments += 1;
    }
    if (addedComments === 0) return;
    const addedLines = Math.max(0, current.nonblank - previous.nonblank);
    if (previous.comments * 10 > previous.nonblank && addedComments * 10 <= addedLines) return;
  }
  return `${path}: ${current.comments}/${current.nonblank} nonblank lines are comments; maximum is 10% for new code.`;
}

const git = (...args) =>
  NodeChildProcess.execFileSync("git", args, {
    maxBuffer: 64 * 1024 * 1024,
    stdio: ["ignore", "pipe", "pipe"],
  });

function readBlobs(objectIds) {
  const ids = [...new Set(objectIds)];
  const blobs = new Map();
  if (ids.length === 0) return blobs;
  const output = NodeChildProcess.execFileSync("git", ["cat-file", "--batch"], {
    input: `${ids.join("\n")}\n`,
    maxBuffer: 256 * 1024 * 1024,
    stdio: ["pipe", "pipe", "pipe"],
  });
  let offset = 0;
  for (const id of ids) {
    const end = output.indexOf(10, offset);
    const [objectId, type, length] = output.subarray(offset, end).toString().split(" ");
    if (objectId !== id || type !== "blob" || !/^\d+$/.test(length))
      throw new Error(`Could not read staged blob ${id}.`);
    const size = Number(length);
    blobs.set(id, output.subarray(end + 1, end + 1 + size));
    offset = end + 1 + size + 1;
  }
  return blobs;
}

export function goFormattingIssues(entries, generated) {
  const files = entries.filter(
    ({ file, blob }) =>
      file.startsWith("packages/prowl-engine/") && file.endsWith(".go") && generated[file] !== blob,
  );
  if (!files.length) return [];
  const dir = NodeFS.mkdtempSync(NodePath.join(NodeOS.tmpdir(), "hyakki-gofmt-"));
  try {
    const lookup = new Map();
    for (const [index, entry] of files.entries()) {
      const path = NodePath.join(dir, `${index}.go`);
      NodeFS.writeFileSync(path, entry.bytes);
      lookup.set(path, entry.file);
    }
    const output = NodeChildProcess.execFileSync("gofmt", ["-l", ...lookup.keys()], {
      maxBuffer: 8 * 1024 * 1024,
    }).toString();
    return output
      .split("\n")
      .filter(Boolean)
      .map((path) => `${lookup.get(path) ?? path}: run gofmt on the staged Go source.`);
  } finally {
    NodeFS.rmSync(dir, { recursive: true, force: true });
  }
}

export function indexedProvenance(stagedEntries, readIndexedBlobs) {
  const baselineBlob = stagedEntries.get(".vite-hooks/prowl-upstream-blobs.json");
  if (!baselineBlob) throw new Error("Prowl provenance manifest must be present in the Git index.");
  const bytes = readIndexedBlobs([baselineBlob]).get(baselineBlob);
  if (!bytes) throw new Error("Prowl provenance manifest blob is unavailable.");
  return JSON.parse(bytes.toString());
}

export function matchesUpstreamBaseline(file, blob, baseline) {
  return typeof blob === "string" && baseline[file] === blob;
}

export function addedLineIssues(diff, upstreamFiles = new Set(), inheritedBaselines = {}) {
  const issues = [];
  let path = "";
  let inHunk = false;
  let inheritedLines = new Map();
  let addedDashes = 0;
  let removedDashes = 0;
  let addedCredits = 0;
  let removedCredits = 0;
  const finish = () => {
    if (upstreamFiles.has(path.startsWith("b/") ? path.slice(2) : path)) {
      addedDashes = removedDashes = addedCredits = removedCredits = 0;
      return;
    }
    if (addedDashes > removedDashes)
      issues.push(`${path}: remove the em dash from the added line.`);
    if (addedCredits > removedCredits) issues.push(`${path}: remove the attribution.`);
    addedDashes = removedDashes = addedCredits = removedCredits = 0;
  };
  for (const line of diff.split("\n")) {
    if (line.startsWith("diff --git ")) {
      finish();
      inHunk = false;
    }
    if (!inHunk && line.startsWith("+++ ")) {
      path = line.slice(4);
      inheritedLines = new Map();
      for (const hash of inheritedBaselines[path.startsWith("b/") ? path.slice(2) : path]
        ?.flaggedLines ?? [])
        inheritedLines.set(hash, (inheritedLines.get(hash) ?? 0) + 1);
    }
    if (line.startsWith("@@")) inHunk = true;
    if (!inHunk || (line[0] !== "+" && line[0] !== "-")) continue;
    if (line[0] === "+") {
      const hash = hashLine(line.slice(1));
      const remaining = inheritedLines.get(hash) ?? 0;
      if (remaining > 0) {
        inheritedLines.set(hash, remaining - 1);
        continue;
      }
    }
    const count = line.split(dash).length - 1;
    const credits = Number(hasAttribution(line.slice(1)));
    if (line[0] === "+") {
      addedDashes += count;
      addedCredits += credits;
    } else {
      removedDashes += count;
      removedCredits += credits;
    }
  }
  finish();
  return issues;
}

function stagedIssues() {
  const diff = git("diff", "--cached", "--no-ext-diff", "--no-textconv", "--unified=0").toString();
  const issues = [];
  const renames = new Map();
  const renamedPaths = git(
    "diff",
    "--cached",
    "--name-status",
    "--diff-filter=R",
    "--find-renames=20%",
    "-z",
  )
    .toString()
    .split("\0");
  for (let index = 0; index + 2 < renamedPaths.length; index += 3)
    renames.set(renamedPaths[index + 2], renamedPaths[index + 1]);
  const files = git("diff", "--cached", "--name-only", "--diff-filter=ACMR", "-z")
    .toString()
    .split("\0")
    .filter((file) => file && (codeFile.test(file) || /^(?:\.vite-hooks|\.githooks)\//.test(file)));
  const stagedEntries = new Map(
    git("ls-files", "--stage", "-z")
      .toString()
      .split("\0")
      .flatMap((entry) => {
        const match = /^(100[67]\d+) ([0-9a-f]+) 0\t([\s\S]+)$/.exec(entry);
        return match ? [[match[3], match[2]]] : [];
      }),
  );
  const provenance = indexedProvenance(stagedEntries, readBlobs);
  const baseline = provenance.blobs;
  const upstreamFiles = new Set(
    [...stagedEntries]
      .filter(([file, blob]) => matchesUpstreamBaseline(file, blob, baseline))
      .map(([file]) => file),
  );
  const addedFiles = new Set(
    git("diff", "--cached", "--name-only", "--diff-filter=A", "-z").toString().split("\0"),
  );
  const inherited = Object.fromEntries(
    Object.entries(provenance.inherited ?? {}).filter(([file]) => addedFiles.has(file)),
  );
  issues.push(...addedLineIssues(diff, upstreamFiles, inherited));
  const stagedBlobs = readBlobs(files.flatMap((file) => stagedEntries.get(file) ?? []));
  issues.push(
    ...goFormattingIssues(
      files.flatMap((file) => {
        const blob = stagedEntries.get(file),
          bytes = stagedBlobs.get(blob);
        return bytes ? [{ file, blob, bytes }] : [];
      }),
      provenance.generatedGo ?? {},
    ),
  );
  const candidates = files.flatMap((file) => {
    const bytes = stagedBlobs.get(stagedEntries.get(file));
    if (!bytes || bytes.includes(0) || upstreamFiles.has(file)) return [];
    const text = bytes.toString();
    return commentDensityIssue(file, text) ? [{ file, text }] : [];
  });
  const previousEntries = new Map(
    git("ls-tree", "-r", "-z", "HEAD")
      .toString()
      .split("\0")
      .flatMap((entry) => {
        const match = /^100[67]\d+ blob ([0-9a-f]+)\t([\s\S]+)$/.exec(entry);
        return match ? [[match[2], match[1]]] : [];
      }),
  );
  const previousBlobs = readBlobs(
    candidates.flatMap(({ file }) => previousEntries.get(renames.get(file) ?? file) ?? []),
  );
  for (const { file, text } of candidates) {
    const previous = previousBlobs.get(previousEntries.get(renames.get(file) ?? file));
    const issue = commentDensityIssue(
      file,
      text,
      previous?.toString(),
      previous ? undefined : provenance.inherited?.[file],
    );
    if (issue) issues.push(issue);
  }
  return [...new Set(issues)];
}

if (process.argv[1] && import.meta.url === NodeURL.pathToFileURL(process.argv[1]).href) {
  const [mode, file] = process.argv.slice(2);
  const issues =
    mode === "staged"
      ? stagedIssues()
      : mode === "message" && file
        ? messageIssues(NodeFS.readFileSync(file, "utf8"))
        : ["Usage: policy.mjs staged | message <file>"];
  for (const issue of issues) console.error(issue);
  if (issues.length) process.exitCode = 1;
}
