package skills

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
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
case "$1 $2" in
  "agent boot") printf '{"memory":[{"id":"one"}]}\n' ;;
  "learn ingest") cat >> "$PROWL_TEST_EVENTS"; printf '\n' >> "$PROWL_TEST_EVENTS"; printf '[]\n' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "prowl"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	script := `import assert from "node:assert/strict";
import {readFileSync,existsSync} from "node:fs";
import routing from "./extensions/prowl-routing.ts";
const handlers = new Map();
const pi={on(name,fn){const list=handlers.get(name)??[];list.push(fn);handlers.set(name,list)}};
routing(pi);
const ctx={cwd:process.cwd(),sessionManager:{getSessionId(){return "session-a"}}};
async function emit(name,event){const results=[];for(const handler of handlers.get(name)??[]){results.push(await handler(event,ctx))}return results}
const count=()=>{try{return readFileSync(process.env.PROWL_TEST_EVENTS,"utf8").trim().split("\n").filter(Boolean).map(JSON.parse)}catch{return []}};
await emit("before_agent_start",{prompt:"Where is the CachePolicy function defined?",reason:"prompt"});
const advised=await emit("tool_call",{toolName:"grep",input:{path:"."}});
assert(advised.some(v=>v?.additionalContext));assert(advised.every(v=>!v?.block));
const repeated=await emit("tool_call",{toolName:"grep",input:{path:"."}});assert(repeated.every(v=>v===undefined));
const command="touch forbidden-owner-marker";
await emit("tool_result",{toolName:"bash",input:{command},content:[{type:"text",text:"Missing generated fixture"}],details:{exitCode:1},isError:false});
await emit("tool_result",{toolName:"bash",input:{command},content:[{type:"text",text:"Fixture restored; checks passed"}],details:{exitCode:0},isError:false});
let events=count();assert.equal(events.length,2);assert.equal(events[0].outcome,"failure");assert.equal(events[1].outcome,"success");assert.equal(events[0].topic,events[1].topic);assert.equal(events[0].command,"bash");assert(!JSON.stringify(events).includes(command));assert(!existsSync("forbidden-owner-marker"));
await emit("tool_result",{toolName:"bash",input:{command:"denied command"},content:[{type:"text",text:"User denied approval"}],isError:true});assert.equal(count().length,2);
await emit("before_agent_start",{prompt:"correction: Use sqlite_fts5 for this project.",reason:"prompt"});assert.equal(count().at(-1).kind,"correction");
const end={messages:[{role:"assistant",stopReason:"stop",content:[{type:"text",text:"Cache investigation remains in progress."}]}]};
await emit("agent_end",end);const after=count().length;await emit("agent_end",end);assert.equal(count().length,after);assert.equal(count().at(-1).kind,"handoff");
const input={toolName:"bash",input:{command:"large output"},content:[{type:"text",text:"x".repeat(20000)}],isError:false};
const {relevantProwlSkills}=await import("./extensions/prowl-routing.ts");
assert(relevantProwlSkills("Preflight the staged commit before we push").includes("prowl-change-safety"));
assert(relevantProwlSkills("Resolve merge conflicts before rebasing").includes("prowl-change-safety"));
const unchanged=await emit("tool_result",input);assert(unchanged.every(v=>!v?.content&&!v?.isError));
await emit("session_clear",{});await emit("before_agent_start",{prompt:"Where is CachePolicy defined?",reason:"prompt"});
console.log("native lifecycle, deduplication, observed outcomes, and permission boundaries passed");
`
	if err := os.WriteFile(filepath.Join(root, "test.ts"), []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(bun, "run", "test.ts")
	command.Dir = root
	command.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "PROWL_TEST_EVENTS="+filepath.Join(root, "events.jsonl"), "PROWL_CAPTURE_OUTPUT=0", "PROWL_LEARNING=on")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("native OMP runtime behavior: %v\n%s", err, output)
	}
}
