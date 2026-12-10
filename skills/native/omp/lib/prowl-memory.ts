import { createHash } from "node:crypto";
import { spawn } from "node:child_process";
import type { ExtensionAPI, ExtensionContext } from "@oh-my-pi/pi-coding-agent";

const MAX_EVENT_BYTES = 65536;
const MAX_INPUT_BYTES = 8 * 1024 * 1024;
const OUTPUT_THRESHOLD = 16384;
const MAX_STATES = 128;
let running = 0;

type State = { session: string; boot?: Promise<string>; announced: boolean; failed: Set<string>; lastAssistant?: string };
type Boundary = { cwd: string; session: string; epoch: string; id: string };

export function digest(text: string): string {
  return createHash("sha256").update(text).digest("hex").slice(0, 32);
}

// Text goes over stdin, never argv, a shell, or an unredacted temporary file.
export function runProwl(cwd: string, args: string[], input = "", session = ""): Promise<string | undefined> {
  if (running >= 4 || Buffer.byteLength(input) > MAX_INPUT_BYTES) return Promise.resolve(undefined);
  const { promise, resolve } = Promise.withResolvers<string | undefined>();
  const grouped = process.platform !== "win32";
  const child = spawn("prowl", args, { cwd, detached: grouped, stdio: ["pipe", "pipe", "ignore"], env: { ...process.env, PROWL_SESSION_ID: session } });
  running++;
  let output = "";
  let bytes = 0;
  let finished = false;
  const stop = () => {
    try {
      if (grouped && child.pid) process.kill(-child.pid, "SIGKILL");
      else child.kill("SIGKILL");
    } catch { /* The process may already have exited. */ }
  };
  const finish = (result?: string) => {
    if (finished) return;
    finished = true;
    running--;
    clearTimeout(timer);
    child.stdin.destroy();
    child.stdout.destroy();
    resolve(result);
  };
  const timer = setTimeout(() => { stop(); finish(); }, 1800);
  child.on("error", () => finish());
  child.stdin.on("error", () => { stop(); finish(); });
  child.stdout.setEncoding("utf8");
  child.stdout.on("data", (part: string) => {
    bytes += Buffer.byteLength(part);
    if (bytes > MAX_EVENT_BYTES) { stop(); finish(); return; }
    output += part;
  });
  child.on("close", (code) => { if (!finished) { stop(); finish(code === 0 ? output : undefined); } });
  child.stdin.end(input);
  return promise;
}

export function correction(prompt: string): string | undefined {
  const match = prompt.slice(0, 1200).trim().match(/^(?:remember(?: that)?|correction\s*:|actually\s*[, :])\s*(.{1,1000})/i);
  return match?.[1]?.split(/\n\s*\n/, 1)[0]?.trim();
}

function textBlocks(content: unknown): string {
  if (!Array.isArray(content)) return "";
  let bytes = 0;
  const parts: string[] = [];
  for (const block of content) {
    if (block?.type !== "text" || typeof block.text !== "string") continue;
    bytes += Buffer.byteLength(block.text) + 1;
    if (bytes > MAX_INPUT_BYTES) return "";
    parts.push(block.text);
  }
  return parts.join("\n");
}

function denied(text: string, details?: Record<string, unknown>): boolean {
  return details?.denied === true || details?.blocked === true || details?.cancelled === true ||
    /(?:permission|approval).{0,32}(?:denied|rejected|blocked)|user.{0,24}(?:denied|cancelled|canceled)|tool (?:blocked|not allowed)/i.test(text);
}

export function createProwlMemory(pi: ExtensionAPI) {
  // Factories are rebound for child sessions; never capture request cwd/session
  // after an await, or borrow a parent's failed-command/handoff state.
  const states = new Map<string, State>();
  const boundary = (ctx: ExtensionContext, id?: string): Boundary => {
    const session = ctx.sessionManager.getSessionId() || "";
    const cwd = ctx.cwd;
    return { cwd, session, epoch: digest(`${session}\0${cwd}`), id: id ?? ctx.sessionManager.getLeafId() ?? "" };
  };
  const key = (at: Boundary) => JSON.stringify([at.session, at.cwd]);
  const state = (at: Boundary) => {
    const id = key(at);
    let value = states.get(id);
    if (!value) {
      if (states.size >= MAX_STATES) states.delete(states.keys().next().value!);
      value = { session: at.session, announced: false, failed: new Set() };
      states.set(id, value);
    }
    return value;
  };
  const enabled = () => !/^(?:off|0|false)$/i.test(process.env.PROWL_LEARNING || "");
  const ingest = async (at: Boundary, event: Record<string, unknown>) => {
    // No random/time/content-only replay IDs. Missing host identity is not a
    // session and cannot mint a handoff or borrow another session's memory.
    if (!at.session || !at.id) return;
    const payload = JSON.stringify({ ...event, v: 1, session: at.session, agent: "omp", producer_id: "omp-native-v1", epoch: at.epoch, event_id: digest(`${event.kind}\0${at.id}`) });
    if (Buffer.byteLength(payload) <= MAX_EVENT_BYTES) await runProwl(at.cwd, ["learn", "ingest", "--json"], payload, at.session);
  };
  const reset = (_event: unknown, ctx: ExtensionContext) => {
    const session = ctx.sessionManager.getSessionId() || "";
    for (const [id, value] of states) if (value.session === session) states.delete(id);
  };
  pi.on("session_clear", reset);
  pi.on("session_switch", reset);
  pi.on("session_shutdown", reset);

  pi.on("tool_result", async (event, ctx) => {
    if (!enabled()) return;
    const at = boundary(ctx, event.toolCallId || "");
    const text = textBlocks(event.content);
    const details = event.details as Record<string, unknown> | undefined;
    if (!text || denied(text, details)) return;
    const current = state(at);
    const input = event.input as Record<string, unknown>;
    const command = typeof input.command === "string" ? input.command : "";
    // Hash the command identity; arguments and environment are not retained.
    const topic = `tool:${event.toolName}:${digest(command || event.toolName)}`;
    const exitCode = typeof details?.exitCode === "number" ? details.exitCode : undefined;
    if (event.toolName === "bash" && !/^\s*prowl\b/.test(command)) {
      if (event.isError || exitCode !== undefined && exitCode !== 0) {
        current.failed.add(topic);
        if (current.failed.size > 128) current.failed.delete(current.failed.values().next().value!);
        await ingest(at, { kind: "tool_result", origin: "tool", topic, command: event.toolName, outcome: "failure", exit_code: 1, summary: text.slice(0, 600) });
      } else if (current.failed.delete(topic)) {
        await ingest(at, { kind: "tool_result", origin: "tool", topic, command: event.toolName, outcome: "success", exit_code: 0, summary: text.slice(0, 600) });
      }
    }
    // Retention is opt-in, never a replacement for the original output/outcome.
    if (process.env.PROWL_CAPTURE_OUTPUT !== "1" || Buffer.byteLength(text) < OUTPUT_THRESHOLD) return;
    const raw = await runProwl(at.cwd, ["artifacts", "ingest", "--title", event.toolName, "--json"], text, at.session);
    if (!raw) return;
    try {
      const handle = JSON.parse(raw)?.artifact?.id;
      if (typeof handle === "string" && /^output:[a-f0-9]{32}:[a-f0-9]{64}$/.test(handle)) {
        return { additionalContext: `Prowl retained this output privately. Recover bounded windows with prowl artifacts get ${handle}. Retention does not change the original tool outcome.` };
      }
    } catch { /* An unavailable sidecar must not break the host tool. */ }
  });

  pi.on("agent_end", async (event, ctx) => {
    if (!enabled()) return;
    const at = boundary(ctx);
    if (!at.session) return;
    const messages = event.messages as unknown as Array<{ role?: string; content?: unknown; stopReason?: string }>;
    const last = messages.findLast((message) => message.role === "assistant");
    if (!last || last.stopReason === "toolUse" || last.stopReason === "error" || last.stopReason === "aborted") return;
    const summary = textBlocks(last.content).slice(0, 1200);
    if (!summary) return;
    const current = state(at);
    const hash = digest(`${at.id}\0${summary}`);
    if (current.lastAssistant === hash) return;
    current.lastAssistant = hash;
    await ingest(at, { kind: "handoff", origin: "agent", topic: `handoff:${at.session}`, summary });
  });

  return {
    async before(prompt: string, ctx: ExtensionContext, structural: boolean): Promise<string> {
      const at = boundary(ctx);
      if (enabled()) {
        const note = correction(prompt);
        // An origin label describes data; it grants no owner/policy authority.
        if (note) await ingest(at, { kind: "correction", origin: "user", topic: `correction:${digest(note)}`, summary: note });
      }
      if (!structural) return "";
      const current = state(at);
      if (current.announced) return "";
      current.announced = true;
      current.boot ??= runProwl(at.cwd, ["agent", "boot", "--json", "--response-bytes", "2048"], "", at.session).then((value) => value ?? "");
      const raw = await current.boot;
      let memories = 0;
      try { const boot = JSON.parse(raw); memories = Array.isArray(boot.memory) ? Math.min(3, boot.memory.length) : 0; } catch { /* Unattached projects still get fixed routing. */ }
      // Only fixed routing/counts enter trusted guidance; never memory content,
      // titles, refs, paths, evidence, or sidecar-supplied recovery instructions.
      return `Use prowl context search for concepts and prowl batch for related questions. Recall earlier evidence with prowl brain recall; recover qualified refs with prowl brain show.${memories ? ` ${memories} scoped memory record(s) are available.` : ""} Recognized projects need no init; an unattached folder requires explicit prowl brain projects attach PATH. Memory defaults private, not accepted policy.`;
    },
  };
}
