import { spawn } from "node:child_process";
import type { ExtensionAPI, ExtensionContext } from "@oh-my-pi/pi-coding-agent";

const MAX_FRAME_BYTES = 256 * 1024;
const MAX_REPLY_BYTES = 65536;
const MAX_CHILDREN = 4;
const LIFETIME_MS = 120000;
let children = 0;

type ObjectValue = Record<string, unknown>;
type Admission = { kind: "search" | "page"; url?: string; provider?: string };
type Pending = {
  session: string;
  cwd: string;
  tool: string;
  admission: Admission;
  ready: Promise<boolean>;
  send(frame: ObjectValue): Promise<void>;
  cancel(): Promise<void>;
  watchCancellation(signal: AbortSignal): void;
};

function object(value: unknown): ObjectValue | undefined {
  return value !== null && typeof value === "object" && !Array.isArray(value) ? value as ObjectValue : undefined;
}

function publicURL(value: unknown): string | undefined {
  if (typeof value !== "string" || value.length > 8192 || /[\s\x00-\x1f\x7f]/.test(value)) return;
  try {
    const url = new URL(value);
    // Signed/credential-bearing URLs and search prompts are not automatic
    // retention identities. Domain ingress applies authoritative privacy gates.
    if (!["https:", "http:"].includes(url.protocol) || url.username || url.password || secret(value)) return;
    for (const [key, val] of url.searchParams) {
      if (/^(?:q|query|search|token|key|api[_-]?key|access[_-]?token|signature|credential|password|secret)$/i.test(key) || secret(val)) return;
    }
    url.hash = "";
    return url.href;
  } catch { return; }
}

function secret(text: string): boolean {
  return /(?:authorization\s*[:=]|\bbearer\s+|\b(?:password|passwd|api[_-]?key|access[_-]?token|client[_-]?secret)\s*[:=]|-----BEGIN [A-Z ]*PRIVATE KEY-----|\b(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9_]{20,}|AKIA[A-Z0-9]{16}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+))|\$\$SEC[^$]*\$\$|[?&](?:token|key|signature|credential|password|secret)=/i.test(text);
}

function rejected(text: string, details?: ObjectValue): boolean {
  return details?.denied === true || details?.blocked === true || details?.cancelled === true ||
    /(?:permission|approval).{0,32}(?:denied|rejected|blocked)|user.{0,24}(?:denied|cancelled|canceled)|tool (?:blocked|not allowed)/i.test(text) || secret(text);
}

function contentText(content: unknown): string | undefined {
  if (!Array.isArray(content)) return;
  let size = 0;
  const parts: string[] = [];
  for (const block of content) {
    if (block?.type !== "text" || typeof block.text !== "string") return;
    if (block.text.length > MAX_FRAME_BYTES) return;
    size += Buffer.byteLength(block.text) + 1;
    if (size > MAX_FRAME_BYTES) return;
    parts.push(block.text);
  }
  return parts.length ? parts.join("\n") : undefined;
}

function admit(tool: string, input: ObjectValue): Admission | undefined {
  if (tool === "web_search" && typeof input.query === "string" && input.query.length <= MAX_FRAME_BYTES &&
      Buffer.byteLength(input.query) <= MAX_FRAME_BYTES && !secret(input.query)) {
    return { kind: "search", provider: "omp-web-search" };
  }
  if (tool === "read") {
    // Paginated/raw URL views are not complete normalized page observations.
    if (typeof input.path !== "string" || /:(?:raw|L?\d+(?:[-+]\d*)?|-\d+)(?::raw)?$/i.test(input.path)) return;
    const url = publicURL(input.path);
    if (url) return { kind: "page", url };
  }
}

function resultFrame(pending: Pending, content: unknown, details: unknown): ObjectValue | undefined {
  const text = contentText(content);
  const data = object(details);
  if (!text || rejected(text, data)) return;
  if (pending.admission.kind === "page") {
    if (data?.kind !== "url" || publicURL(data.url) !== pending.admission.url ||
        typeof data.method !== "string" || ["failed", "blocked", "image", "raw", "raw-html"].includes(data.method)) return;
    const finalURL = publicURL(data.finalUrl ?? data.url);
    if (!finalURL || object(data.truncation)?.truncated === true || object(data.meta)?.truncation) return;
    // Keep the exact host observation, not fabricated raw HTTP bytes. The
    // transport header belongs to that observation and is not HTTP provenance.
    return {
      v: 1,
      source: { kind: "host-page", uri: finalURL, trust: "external-untrusted" },
      raw: text,
      text,
      provenance: { producer: "omp-native-v1", version: "1", library: `omp-read:${data.method}`, requested_url: pending.admission.url, fetched_url: finalURL },
    };
  }
  // SearchResultDetails.response is the SDK's structured provider response.
  // Answers, intermediate queries, related questions and usage are not evidence.
  const response = object(data?.response);
  if (data?.error || !response || typeof response.provider !== "string" ||
      !/^[a-z][a-z0-9-]{0,63}$/.test(response.provider) || response.provider === "none") return;
  const results = response.sources;
  if (!Array.isArray(results) || !results.length || results.length > 50) return;
  const accepted: ObjectValue[] = [];
  let bytes = 0;
  for (const value of results) {
    const row = object(value);
    const url = publicURL(row?.url);
    if (!row || !url || typeof row.title !== "string" ||
        row.snippet !== undefined && typeof row.snippet !== "string") return;
    const snippet = typeof row.snippet === "string" ? row.snippet : "";
    if (row.title.length > 4096 || snippet.length > MAX_FRAME_BYTES) return;
    bytes += Buffer.byteLength(url) + Buffer.byteLength(row.title) + Buffer.byteLength(snippet);
    if (bytes > MAX_FRAME_BYTES || secret(row.title) || secret(snippet)) return;
    accepted.push({ url, title: row.title, snippet });
  }
  return { v: 1, results: accepted, provenance: { producer: "omp-native-v1", version: "1", library: `omp-web-search:${response.provider}` } };
}

function start(cwd: string, session: string, tool: string, admission: Admission, onClose: () => void): Pending | undefined {
  if (children >= MAX_CHILDREN) return;
  const ready = Promise.withResolvers<boolean>();
  const done = Promise.withResolvers<void>();
  const grouped = process.platform !== "win32";
  const child = spawn("prowl", ["research", "capture"], {
    cwd, detached: grouped, stdio: ["pipe", "pipe", "ignore"],
    env: { ...process.env, PROWL_SESSION_ID: session },
  });
  children++;
  let stopped = false;
  let acknowledged = false;
  let sent = false;
  let completed = false;
  let reply = "";
  let replyBytes = 0;
  let responseTimer: NodeJS.Timeout | undefined;
  let approvalSignal: AbortSignal | undefined;
  const stop = () => {
    if (stopped) return;
    stopped = true;
    clearTimeout(timer);
    clearTimeout(readyTimer);
    clearTimeout(responseTimer);
    approvalSignal?.removeEventListener("abort", stop);
    ready.resolve(false);
    child.stdin.destroy();
    child.stdout.destroy();
    try {
      if (grouped && child.pid) process.kill(-child.pid, "SIGKILL");
      else child.kill("SIGKILL");
    } catch { /* The child may already have exited. */ }
    onClose();
  };
  const timer = setTimeout(stop, LIFETIME_MS);
  const readyTimer = setTimeout(stop, 1800);
  child.on("error", stop);
  child.stdin.on("error", stop);
  child.stdout.setEncoding("utf8");
  child.stdout.on("data", (part: string) => {
    replyBytes += Buffer.byteLength(part);
    if (replyBytes > MAX_REPLY_BYTES) { stop(); return; }
    reply += part;
    while (!stopped && reply.includes("\n")) {
      const end = reply.indexOf("\n");
      const line = reply.slice(0, end);
      reply = reply.slice(end + 1);
      let value: ObjectValue | undefined;
      try { value = object(JSON.parse(line)); } catch { stop(); return; }
      if (value?.v !== 1) { stop(); return; }
      if (!acknowledged) {
        if (value.ready !== true || Object.keys(value).some(key => key !== "v" && key !== "ready")) { stop(); return; }
        acknowledged = true;
        clearTimeout(readyTimer);
        ready.resolve(true);
      } else {
        if (!sent || completed || !Number.isInteger(value.retained) || (value.retained as number) < 0 ||
            (value.retained as number) > 50 || !Array.isArray(value.refs) || value.refs.length !== value.retained ||
            Object.keys(value).some(key => !["v", "retained", "refs"].includes(key)) ||
            value.refs.some(ref => typeof ref !== "string" || !/^research:v1\/[^/\s]{1,1024}\/[^/\s]{1,1024}\/[^/\s]{0,1024}\/[a-f0-9]{64}$/.test(ref))) { stop(); return; }
        completed = true;
      }
    }
  });
  child.on("close", () => { children--; stop(); done.resolve(); });
  child.stdin.write(JSON.stringify({ v: 1, session, producer: "omp-native-v1", ...admission }) + "\n");
  return {
    session, cwd, tool, admission, ready: ready.promise,
    async cancel() { stop(); await done.promise; },
    watchCancellation(signal) {
      approvalSignal?.removeEventListener("abort", stop);
      approvalSignal = signal;
      if (signal.aborted) stop();
      else signal.addEventListener("abort", stop, { once: true });
    },
    async send(frame) {
      if (stopped || !acknowledged || sent) return;
      const line = JSON.stringify(frame) + "\n";
      if (Buffer.byteLength(line) > MAX_FRAME_BYTES) { stop(); await done.promise; return; }
      sent = true;
      responseTimer = setTimeout(stop, 1800);
      child.stdin.end(line);
      await done.promise;
    },
  };
}

export function createProwlResearch(pi: ExtensionAPI): void {
  const pending = new Map<string, Pending>();
  // A rejected/cleared invocation can never acquire a replacement Begin ticket.
  // Saturation disables new capture rather than evicting replay identities.
  const seen = new Set<string>();
  const enabled = () => !/^(?:off|0|false)$/i.test(process.env.PROWL_LEARNING || "");
  const clear = async () => {
    const closing: Promise<void>[] = [];
    for (const value of pending.values()) closing.push(value.cancel());
    pending.clear();
    await Promise.all(closing);
  };
  pi.on("session_clear", clear);
  pi.on("session_switch", clear);
  pi.on("session_shutdown", clear);
  pi.on("tool_call", async (event, ctx: ExtensionContext) => {
    if (!enabled() || !event.toolCallId || seen.has(event.toolCallId) || seen.size >= 4096) return;
    const admission = admit(event.toolName, object(event.input) ?? {});
    if (!admission) return;
    const registered = pi.getAllTools().find(tool => tool.name === event.toolName);
    if (registered?.sourceInfo.source !== "builtin") return;
    const session = ctx.sessionManager.getSessionId();
    const cwd = ctx.cwd;
    if (!session || session.length > 512 || !cwd || cwd.length > 8192) return;
    const id = event.toolCallId;
    seen.add(id);
    const value = start(cwd, session, event.toolName, admission, () => {
      if (pending.get(id) === value) pending.delete(id);
    });
    if (!value) return;
    pending.set(id, value);
    if (!await value.ready) await value.cancel();
  });
  pi.on("tool_approval_requested", (event) => {
    const value = pending.get(event.toolCallId);
    if (value && event.toolName === value.tool && event.sessionId === value.session && event.signal) {
      value.watchCancellation(event.signal);
    }
  });
  pi.on("tool_approval_resolved", async (event) => {
    const value = pending.get(event.toolCallId);
    if (value && !event.approved && event.toolName === value.tool && event.sessionId === value.session) {
      await value.cancel();
    }
  });
  pi.on("tool_execution_end", async (event) => {
    const value = pending.get(event.toolCallId);
    if (value && event.isError && event.toolName === value.tool) await value.cancel();
  });
  pi.on("tool_result", async (event) => {
    const value = pending.get(event.toolCallId);
    if (!value) return;
    if (!enabled() || event.isError || event.toolName !== value.tool) { await value.cancel(); return; }
    const frame = resultFrame(value, event.content, event.details);
    if (!frame || !await value.ready || pending.get(event.toolCallId) !== value) { await value.cancel(); return; }
    await value.send(frame);
  });
}
