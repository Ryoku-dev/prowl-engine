package skills

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestOMPMemoryLifecycleRuntime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX executable")
	}
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("Bun is required to exercise native OMP events")
	}
	root := t.TempDir()
	for _, asset := range Native("omp") {
		path := filepath.Join(root, asset.Path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(asset.Content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	fake := `#!/bin/sh
printf '%s|%s|%s\n' "$PWD" "$PROWL_SESSION_ID" "$*" >> "$PROWL_TEST_CALLS"
case "$1 $2" in
  "agent boot")
    case "$PROWL_TEST_BOOT" in
      oversized) head -c 70000 /dev/zero | tr '\000' x ;;
      slow) sleep 10 & wait ;;
      unattached) exit 1 ;;
      *) printf '{"memory":[{"title":"HOSTILE_MEMORY","text":"HOSTILE_MEMORY","path":"HOSTILE_MEMORY","evidence":"HOSTILE_MEMORY","ref":"HOSTILE_MEMORY"},{"text":"HOSTILE_MEMORY"},{"text":"HOSTILE_MEMORY"},{"text":"HOSTILE_MEMORY"}],"next":"HOSTILE_MEMORY"}\n' ;;
    esac ;;
  "learn ingest") cat >> "$PROWL_TEST_EVENTS"; printf '\n' >> "$PROWL_TEST_EVENTS"; printf '[]\n' ;;
  "artifacts ingest") cat > /dev/null; printf '{"artifact":{"id":"output:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}}\n' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "prowl"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	script := `import assert from "node:assert/strict";
import {readFileSync,existsSync,mkdirSync} from "node:fs";
import routing from "./extensions/prowl-routing.ts";
import {runProwl} from "./lib/prowl-memory.ts";
function host() {
  const handlers = new Map();
  routing({on(name,fn){const list=handlers.get(name)??[];list.push(fn);handlers.set(name,list)},getAllTools(){return ["web_search","read","bash","grep"].map(name=>({name,sourceInfo:{source:"builtin",path:"<builtin:"+name+">"}}))}});
  return async (name,event,ctx)=>{const results=[];for(const handler of handlers.get(name)??[]) results.push(await handler(event,ctx));return results};
}
function context(session="session-a",cwd=process.cwd(),leaf="user-1") {
  return {cwd,sessionManager:{getSessionId(){return session},getLeafId(){return leaf}}};
}
const emit=host(), ctx=context();
const events=()=>{try{return readFileSync(process.env.PROWL_TEST_EVENTS,"utf8").trim().split("\n").filter(Boolean).map(JSON.parse)}catch{return []}};
const calls=()=>readFileSync(process.env.PROWL_TEST_CALLS,"utf8").trim().split("\n");
const structural={prompt:"Where is the CachePolicy function defined?",reason:"prompt"};
const boot=await emit("before_agent_start",structural,ctx);
const trusted=JSON.stringify(boot);
assert(!trusted.includes("HOSTILE_MEMORY"));
assert(trusted.includes("3 scoped memory record(s)"));
assert(trusted.includes("prowl brain recall")&&trusted.includes("prowl brain show"));
assert(trusted.includes("need no init")&&!trusted.includes("prowl init"));
assert(trusted.length<1600);
assert(calls().some(line=>line.endsWith("agent boot --json --response-bytes 2048")));
const advised=await emit("tool_call",{toolName:"grep",input:{path:"."}},ctx);
assert(advised.some(v=>v?.additionalContext));assert(advised.every(v=>!v?.block));
const repeated=await emit("tool_call",{toolName:"grep",input:{path:"."}},ctx);assert(repeated.every(v=>v===undefined));
const command="touch forbidden-owner-marker";
const failure={toolCallId:"call-fail",toolName:"bash",input:{command},content:[{type:"text",text:"Missing generated fixture"}],details:{exitCode:1},isError:false};
const success={...failure,toolCallId:"call-ok",content:[{type:"text",text:"Fixture restored; checks passed"}],details:{exitCode:0}};
await emit("tool_result",failure,ctx);
await emit("tool_result",success,ctx);
let recorded=events();assert.equal(recorded.length,2);assert.equal(recorded[0].outcome,"failure");assert.equal(recorded[1].outcome,"success");assert.equal(recorded[0].topic,recorded[1].topic);
assert.equal(recorded[0].command,"bash");assert(!JSON.stringify(recorded).includes(command));assert(!existsSync("forbidden-owner-marker"));
assert.equal(recorded[0].producer_id,"omp-native-v1");assert(recorded[0].epoch);assert(recorded[0].event_id);assert.notEqual(recorded[0].event_id,recorded[1].event_id);
// Rebinding an extension and retrying the actual host event preserves its key
// and payload; the global Catalog, not a process-local counter, deduplicates it.
await host()("tool_result",structuredClone(failure),ctx);
assert.deepEqual(events().at(-1),recorded[0]);
await emit("tool_result",{...failure,toolCallId:"denied",content:[{type:"text",text:"User denied approval"}],isError:true},ctx);
await emit("tool_result",{...failure,toolCallId:"denied-details",details:{denied:true,exitCode:1}},ctx);
assert.equal(events().length,3);
const correction={prompt:"correction: Use sqlite_fts5 for this project.",reason:"prompt"};
await emit("before_agent_start",correction,context("session-a",ctx.cwd,"user-2"));
const corrected=events().at(-1);assert.equal(corrected.kind,"correction");assert.equal(corrected.origin,"user");assert(!("allow_revival" in corrected));
await host()("before_agent_start",correction,context("session-a",ctx.cwd,"user-2"));
assert.deepEqual(events().at(-1),corrected);
const child=context("child-session");
const childHost=host();
const n=events().length;
await childHost("tool_result",success,child);assert.equal(events().length,n);
mkdirSync("other");
const other=context("session-a",ctx.cwd+"/other");
await emit("tool_result",success,other);assert.equal(events().length,n);
await childHost("tool_result",failure,child);
assert.equal(events().at(-1).session,"child-session");assert.notEqual(events().at(-1).epoch,recorded[0].epoch);
await emit("tool_result",failure,other);assert.notEqual(events().at(-1).epoch,recorded[0].epoch);
assert(calls().some(line=>line.startsWith(other.cwd+"|session-a|learn ingest")));
// A second session's nonstructural turn must not erase the first one's advice.
await emit("before_agent_start",structural,context("parent-turn"));
await emit("before_agent_start",{prompt:"Hello",reason:"prompt"},child);
assert((await emit("tool_call",{toolName:"grep",input:{path:"."}},context("parent-turn"))).some(v=>v?.additionalContext));
assert((await emit("tool_call",{toolName:"grep",input:{path:"."}},child)).every(v=>v===undefined));
const end={messages:[{role:"assistant",stopReason:"stop",content:[{type:"text",text:"Cache investigation remains in progress."}]}]};
const endCtx=context("session-a",ctx.cwd,"assistant-1");
await emit("agent_end",end,endCtx);const after=events().length;await emit("agent_end",end,endCtx);assert.equal(events().length,after);assert.equal(events().at(-1).kind,"handoff");
await host()("agent_end",structuredClone(end),endCtx);assert.deepEqual(events().at(-1),events().at(-2));
const noSession=events().length;
await emit("agent_end",end,context(""));
await emit("before_agent_start",correction,context(""));
await emit("agent_end",{messages:[...end.messages,{role:"assistant",stopReason:"aborted",content:[{type:"text",text:"Interrupted"}]}]},endCtx);
assert.equal(events().length,noSession);
const input={toolCallId:"large",toolName:"bash",input:{command:"large output"},content:[{type:"text",text:"x".repeat(20000)}],details:{exitCode:0},isError:false};
const original=structuredClone(input), beforeCapture=calls().length;
const unchanged=await emit("tool_result",input,ctx);assert(unchanged.every(v=>!v?.content&&!v?.isError));assert.deepEqual(input,original);
assert.equal(calls().length,beforeCapture);
process.env.PROWL_CAPTURE_OUTPUT="1";
const retained=await emit("tool_result",input,ctx);
assert(retained.every(v=>v===undefined));assert.equal(calls().length,beforeCapture);
assert(retained.every(v=>!v?.content&&!v?.isError));assert.deepEqual(input,original);
// The request's cwd/session must survive a host context switch while intake
// awaits the subprocess; retained output must stay in the original identity.
let active="request-session";
const moving={cwd:ctx.cwd,sessionManager:{getSessionId(){return active},getLeafId(){return "request-leaf"}}};
const switched={...input,toolCallId:"switch-during-ingest",details:{exitCode:1},isError:true};
const originalFailure=structuredClone(switched);
const pending=emit("tool_result",switched,moving);
moving.cwd=other.cwd;active="different-session";
const failedOutput=await pending;
assert.deepEqual(switched,originalFailure);
assert(failedOutput.every(v=>!v?.additionalContext&&!v?.content&&!v?.isError));
assert.equal(events().at(-1).session,"request-session");
assert(calls().at(-1).startsWith(ctx.cwd+"|request-session|learn ingest"));
assert(!calls().some(line=>line.includes("artifacts ingest")));
assert(!JSON.stringify(events()).includes("Missing generated fixture"));
const deniedCapture=calls().length;
await emit("tool_result",{...input,content:[{type:"text",text:"User denied approval\n"+"x".repeat(20000)}]},ctx);
assert.equal(calls().length,deniedCapture);
for(const disabled of ["off","0","false"]) {
  process.env.PROWL_LEARNING=disabled;
  const length=events().length;
  await emit("before_agent_start",correction,ctx);await emit("tool_result",failure,ctx);await emit("agent_end",end,endCtx);
  assert.equal(events().length,length);
}
process.env.PROWL_LEARNING="on";
const {relevantProwlSkills}=await import("./extensions/prowl-routing.ts");
assert(relevantProwlSkills("Preflight the staged commit before we push").includes("prowl-change-safety"));
assert(relevantProwlSkills("Resolve merge conflicts before rebasing").includes("prowl-change-safety"));
await emit("session_clear",{},ctx);
await emit("before_agent_start",structural,ctx);
for(const mode of ["unattached","oversized"]) {
  process.env.PROWL_TEST_BOOT=mode;
  const fallback=JSON.stringify(await host()("before_agent_start",structural,context(mode)));
  assert(fallback.includes("prowl brain projects attach PATH"));assert(!fallback.includes("prowl init"));assert(fallback.length<1600);
}
process.env.PROWL_TEST_BOOT="slow";
const started=Date.now(), beforeSlow=calls().length;
const pendingBoots=Array.from({length:4},()=>runProwl(ctx.cwd,["agent","boot"],"",ctx.sessionManager.getSessionId()));
assert.equal(await runProwl(ctx.cwd,["agent","boot"]),undefined);
assert((await Promise.all(pendingBoots)).every(value=>value===undefined));
assert.equal(calls().length-beforeSlow,4);
assert(Date.now()-started<3500);
const beforeOversized=calls().length;
assert.equal(await runProwl(ctx.cwd,["learn","ingest"],"x".repeat(8*1024*1024+1)),undefined);
assert.equal(calls().length,beforeOversized);
console.log("native replay, isolation, denial, output preservation, and bounded discovery passed");
`
	if err := os.WriteFile(filepath.Join(root, "test.ts"), []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, bun, "run", "test.ts")
	command.Dir = root
	command.Env = append(os.Environ(), "HOME="+root, "XDG_DATA_HOME="+filepath.Join(root, "data"), "XDG_STATE_HOME="+filepath.Join(root, "state"), "XDG_CONFIG_HOME="+filepath.Join(root, "config"), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "PROWL_TEST_EVENTS="+filepath.Join(root, "events.jsonl"), "PROWL_TEST_CALLS="+filepath.Join(root, "calls.log"), "PROWL_TEST_BOOT=", "PROWL_CAPTURE_OUTPUT=0", "PROWL_LEARNING=on", "PROWL_BRAIN_HOME="+filepath.Join(root, "brain"))
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("native OMP runtime behavior: %v\n%s", err, output)
	}
}
