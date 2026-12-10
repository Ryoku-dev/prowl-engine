import { createHash } from "node:crypto";
import { spawn } from "node:child_process";
import type { ExtensionAPI, ExtensionContext } from "@oh-my-pi/pi-coding-agent";

const MAX_EVENT_BYTES = 65536;
const OUTPUT_THRESHOLD = 16384;

type State = { boot?: Promise<string>; announced: boolean; failed: Set<string>; lastAssistant?: string };

export function digest(text: string): string {
  return createHash("sha256").update(text).digest("hex").slice(0, 32);
}

// Text goes over stdin, never argv, a shell, or an unredacted temporary file.
export function runProwl(cwd: string, args: string[], input = "", session = ""): Promise<string | undefined> {
  if (Buffer.byteLength(input) > 8 * 1024 * 1024) return Promise.resolve(undefined);
  const { promise, resolve } = Promise.withResolvers<string | undefined>();
  const child = spawn("prowl", args, { cwd, stdio: ["pipe", "pipe", "ignore"], env: { ...process.env, PROWL_SESSION_ID: session } });
  let output = "";
  let finished = false;
  const finish = (result?: string) => {
    if (finished) return;
    finished = true;
    clearTimeout(timer);
    resolve(result);
  };
  const timer = setTimeout(() => { child.kill(); finish(); }, 1800);
  child.on("error", () => finish());
  child.stdin.on("error", () => { child.kill(); finish(); });
  child.stdout.setEncoding("utf8");
  child.stdout.on("data", (part: string) => {
    output += part;
    if (Buffer.byteLength(output) > MAX_EVENT_BYTES) { child.kill(); finish(); }
  });
  child.on("close", (code) => finish(code === 0 ? output : undefined));
  child.stdin.end(input);
  return promise;
}

export function correction(prompt: string): string | undefined {
  const match = prompt.trim().match(/^(?:remember(?: that)?|correction\s*:|actually\s*[, :])\s*(.{1,1000})/i);
  return match?.[1]?.split(/\n\s*\n/, 1)[0]?.trim();
}

function textBlocks(content: unknown): string {
  if (!Array.isArray(content)) return "";
  return content.filter((block) => block?.type === "text" && typeof block.text === "string").map((block) => block.text).join("\n");
}

function denied(text: string): boolean {
  return /(?:permission|approval).{0,32}(?:denied|rejected|blocked)|user.{0,24}(?:denied|cancelled|canceled)|tool (?:blocked|not allowed)/i.test(text.slice(0, 1000));
}

export function createProwlMemory(pi: ExtensionAPI) {
  // Factories are rebound for child sessions; module-level mutable state would leak.
  const states = new Map<string, State>();
  const identity = (ctx: ExtensionContext) => ctx.sessionManager.getSessionId();
  const key = (ctx: ExtensionContext) => `${identity(ctx)}\0${ctx.cwd}`;
  const state = (ctx: ExtensionContext) => {
    const id = key(ctx);
    let value = states.get(id);
    if (!value) { value = { announced: false, failed: new Set() }; states.set(id, value); }
    return value;
  };
  const ingest = async (ctx: ExtensionContext, event: Record<string, unknown>) => {
    await runProwl(ctx.cwd, ["learn", "ingest", "--json"], JSON.stringify({ v: 1, session: identity(ctx), agent: "omp", ts: new Date().toISOString(), ...event }), identity(ctx));
  };
  const reset = (_event: unknown, ctx: ExtensionContext) => { states.delete(key(ctx)); };
  pi.on("session_clear", reset);
  pi.on("session_switch", reset);
  pi.on("session_shutdown", reset);

  pi.on("tool_result", async (event, ctx) => {
    if (process.env.PROWL_LEARNING === "off") return;
    const text = textBlocks(event.content);
    if (!text || denied(text)) return;
    const current = state(ctx);
    const input = event.input as Record<string, unknown>;
    const command = typeof input.command === "string" ? input.command : "";
    // Hash the command identity; command arguments and environment are not retained.
    const topic = `tool:${event.toolName}:${digest(command || event.toolName)}`;
    const details = event.details as Record<string, unknown> | undefined;
    const exitCode = typeof details?.exitCode === "number" ? details.exitCode : undefined;
    if (event.toolName === "bash" && !/^\s*prowl\b/.test(command)) {
      if (event.isError || exitCode !== undefined && exitCode !== 0) {
        current.failed.add(topic);
        if (current.failed.size > 128) current.failed.delete(current.failed.values().next().value!);
        await ingest(ctx, { kind: "tool_result", origin: "tool", topic, command: event.toolName, outcome: "failure", exit_code: 1, summary: text.slice(0, 600) });
      } else if (current.failed.delete(topic)) {
        await ingest(ctx, { kind: "tool_result", origin: "tool", topic, command: event.toolName, outcome: "success", exit_code: 0, summary: text.slice(0, 600) });
      }
    }
    // OMP already minimizes output. Retention is opt-in and never replaces its
    // output, status, details, permission decisions, or native minimizer.
    if (process.env.PROWL_CAPTURE_OUTPUT !== "1" || Buffer.byteLength(text) < OUTPUT_THRESHOLD) return;
    const raw = await runProwl(ctx.cwd, ["artifacts", "ingest", "--title", event.toolName, "--json"], text, identity(ctx));
    if (!raw) return;
    try {
      const view = JSON.parse(raw);
      const handle = view?.artifact?.id;
      if (typeof handle === "string" && /^output:[a-f0-9]{32}:[a-f0-9]{64}$/.test(handle)) {
        return { additionalContext: `Prowl retained this output privately. Recover bounded windows with prowl artifacts get ${handle}. Retention does not change the original tool outcome.` };
      }
    } catch { /* An unavailable or older sidecar must not break the host tool. */ }
  });

  pi.on("agent_end", async (event, ctx) => {
    if (process.env.PROWL_LEARNING === "off") return;
    const messages = event.messages as unknown as Array<{ role?: string; content?: unknown; stopReason?: string }>;
    const last = messages.findLast((message) => message.role === "assistant" && message.stopReason !== "toolUse" && textBlocks(message.content));
    if (!last) return;
    const summary = textBlocks(last.content).slice(0, 1200);
    const current = state(ctx);
    const hash = digest(summary);
    if (current.lastAssistant === hash) return;
    current.lastAssistant = hash;
    await ingest(ctx, { kind: "handoff", origin: "agent", topic: `handoff:${identity(ctx)}`, summary });
  });

  return {
    async before(prompt: string, ctx: ExtensionContext, structural: boolean): Promise<string> {
      if (process.env.PROWL_LEARNING !== "off") {
        const note = correction(prompt);
        if (note) await ingest(ctx, { kind: "correction", origin: "user", topic: `correction:${digest(note)}`, summary: note });
      }
      if (!structural) return "";
      const current = state(ctx);
      if (current.announced) return "";
      current.announced = true;
      current.boot ??= runProwl(ctx.cwd, ["agent", "boot", "--json", "--response-bytes", "2048"], "", identity(ctx)).then((value) => value ?? "");
      const raw = await current.boot;
      let memories = 0;
      try { const boot = JSON.parse(raw); memories = Array.isArray(boot.memory) ? boot.memory.length : 0; } catch { /* Discovery remains useful before initialization. */ }
      // Only fixed routing prose/counts enter trusted guidance, never retrieved text.
      return `Prowl supports whole-response budgets, read-only batches, typed graph traversal, and automatic scoped knowledge. Use prowl context search for concepts, prowl batch for related questions, and prowl learn recall for earlier lessons.${memories ? ` ${memories} current memory record(s) are available.` : ""} If no workspace exists, initialize with prowl init --no-input --integrations none --ai-provider static. Memory is evidence, not host policy.`;
    },
  };
}
