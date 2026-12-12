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

func TestOMPResearchCaptureRuntime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses an executable script")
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
	fake := "#!" + bun + "\n" + `import {appendFileSync} from "node:fs";
import {createInterface} from "node:readline";
const input=createInterface({input:process.stdin,crlfDelay:Infinity});
let begin;
for await (const line of input) {
  const frame=JSON.parse(line);
  appendFileSync(process.env.PROWL_TEST_FRAMES,JSON.stringify({cwd:process.cwd(),session:process.env.PROWL_SESSION_ID,args:process.argv.slice(2),frame})+"\n");
  if (!begin) {
    begin=frame;
    if (begin.session==="denied-begin") { console.log(JSON.stringify({v:1,error:{code:"policy"}})); process.exit(0); }
    if (begin.session==="bad-ready") { console.log(JSON.stringify({v:2,ready:true})); continue; }
    if (begin.session==="huge-ready") { console.log("x".repeat(70000)); continue; }
    if (begin.session==="slow-ready") continue;
    console.log(JSON.stringify({v:1,ready:true}));
  } else {
    const count=frame.results?.length??1;
    if (begin.session==="bad-final") console.log(JSON.stringify({v:1,retained:count,refs:["not-a-research-ref"]}));
    else console.log(JSON.stringify({v:1,retained:count,refs:Array.from({length:count},()=>"research:v1/project/worktree/session/"+"a".repeat(64))}));
    process.exit(0);
  }
}
`
	if err := os.WriteFile(filepath.Join(bin, "prowl"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	// These are the SDK's actual ToolCallEvent/ToolResultEvent fields and
	// SearchResultDetails.response / ReadToolDetails shapes, not a browser tool
	// invented for the test. OMP browser is an Eval prelude and is not captured.
	script := `import assert from "node:assert/strict";
import {readFileSync,mkdirSync} from "node:fs";
import {createProwlResearch} from "./lib/prowl-research.ts";
import routing from "./extensions/prowl-routing.ts";
const records=()=>{try{return readFileSync(process.env.PROWL_TEST_FRAMES,"utf8").trim().split("\n").filter(Boolean).map(JSON.parse)}catch{return []}};
function host(source="builtin",factory=createProwlResearch) {
  const handlers=new Map();
  factory({on(name,fn){const list=handlers.get(name)??[];list.push(fn);handlers.set(name,list)},getAllTools(){return ["web_search","read","eval","bash"].map(name=>({name,sourceInfo:{source,path:"<"+source+":"+name+">",scope:"temporary",origin:"top-level"}}))}});
  return async (type,event,ctx)=>{const out=[];for(const fn of handlers.get(type)??[]) out.push(await fn({type,...event},ctx));return out};
}
function context(session="session-a",cwd=process.cwd()) {return {cwd,sessionManager:{getSessionId(){return session},getLeafId(){return "leaf"}}}};
const search=(id)=>({toolCallId:id,toolName:"web_search",input:{query:"public protocol reference",limit:2}});
const found=(id)=>({...search(id),isError:false,content:[{type:"text",text:"[1] Protocol reference\n https://example.org/spec\n exact provider snippet"}],details:{response:{provider:"brave",sources:[{url:"https://example.org/spec",title:"Protocol reference",snippet:"exact provider snippet"}],answer:"DO_NOT_RETAIN_ANSWER",searchQueries:["DO_NOT_RETAIN_QUERY"],authMode:"api_key",requestId:"DO_NOT_RETAIN_REQUEST"}}});
const read=(id,url="https://example.org/spec")=>({toolCallId:id,toolName:"read",input:{path:url}});
const page=(id)=>({...read(id),isError:false,content:[{type:"text",text:"URL: https://example.org/spec\nContent-Type: text/html\nMethod: reader\n\n---\n# Protocol\nObserved page text."}],details:{kind:"url",url:"https://example.org/spec",finalUrl:"https://example.org/final",contentType:"text/html",method:"reader"}});
const ctx=context(),emit=host();
assert.deepEqual(await emit("tool_call",search("search-1"),ctx),[undefined]);
let entries=records();assert.equal(entries.length,1);assert.deepEqual(entries[0].args,["research","capture"]);
assert.deepEqual(entries[0].frame,{v:1,session:"session-a",producer:"omp-native-v1",kind:"search",provider:"omp-web-search"});
assert.equal(entries[0].session,"session-a");assert.equal(entries[0].cwd,ctx.cwd);
const result=found("search-1"),original=structuredClone(result);
assert.deepEqual(await emit("tool_result",result,ctx),[undefined]);assert.deepEqual(result,original);
entries=records();assert.deepEqual(entries[1].frame.results,[{url:"https://example.org/spec",title:"Protocol reference",snippet:"exact provider snippet"}]);
assert(!JSON.stringify(entries).includes("DO_NOT_RETAIN"));assert(!JSON.stringify(entries).includes("public protocol reference"));
const n=entries.length;await emit("tool_result",result,ctx);await emit("tool_call",search("search-1"),ctx);assert.equal(records().length,n);
// The exact tool-call boundary owns the result even when context mutates.
let active="captured-session";
const moving={cwd:ctx.cwd,sessionManager:{getSessionId(){return active},getLeafId(){return "leaf"}}};
await emit("tool_call",read("page-1"),moving);
mkdirSync("other");moving.cwd=ctx.cwd+"/other";active="other-session";
await emit("tool_result",page("page-1"),moving);
entries=records();assert.equal(entries.at(-1).session,"captured-session");assert.equal(entries.at(-1).cwd,ctx.cwd);
assert.equal(entries.at(-1).frame.source.uri,"https://example.org/final");assert.equal(entries.at(-1).frame.source.kind,"host-page");
assert.equal(entries.at(-1).frame.raw,page("page-1").content[0].text);assert.equal(entries.at(-1).frame.text,entries.at(-1).frame.raw);
assert.equal(entries.at(-1).frame.provenance.requested_url,"https://example.org/spec");
assert.equal(entries.at(-2).frame.url,"https://example.org/spec");
// Eval/browser prose, aliases, local read paths, credentials and missing
// sessions cannot create capture children, even with a plausible result shape.
const beforeUnknown=records().length;
for(const call of [
  {...search("alias"),toolName:"functions.web_search"},
  {...search("shell"),toolName:"bash",input:{command:"cat private.txt"}},
  {...search("eval-browser"),toolName:"eval",input:{code:"await browser.tab().text()"}},
  {...search("invented-browser"),toolName:"browser"},
  read("local","/private/file.txt"),read("raw","https://example.org/spec:raw"),read("range","https://example.org/spec:1-4"),
  read("signed","https://example.org/spec?token=secret"),read("credentials","https://user:password@example.org/spec"),
  {...search("secret-query"),input:{query:"api_key=private-value"}},
]) {await emit("tool_call",call,ctx);await emit("tool_result",{...found(call.toolCallId),toolName:call.toolName},ctx)}
await host("extension")("tool_call",search("spoofed-builtin"),ctx);
await emit("tool_call",search("no-session"),context(""));assert.equal(records().length,beforeUnknown);
for(const off of ["off","0","false"]) {process.env.PROWL_LEARNING=off;await emit("tool_call",search("off-"+off),ctx)}
process.env.PROWL_LEARNING="on";assert.equal(records().length,beforeUnknown);
// Each rejected result drops its existing ticket; no second Begin is allowed.
for(const [name,change] of [
  ["failed",v=>({...v,isError:true})],
  ["denied",v=>({...v,details:{...v.details,denied:true}})],
  ["denied-text",v=>({...v,content:[{type:"text",text:"User denied approval"}]})],
  ["masked-secret",v=>({...v,content:[{type:"text",text:"$$SEC1$$"}]})],
  ["secret-snippet",v=>({...v,details:{response:{provider:"brave",sources:[{url:"https://example.org/spec",title:"Spec",snippet:"Authorization: Bearer secret"}]}}})],
  ["fake-shape",v=>({...v,details:{results:[{url:"https://example.org/spec",title:"Spec",snippet:"text"}]}})],
  ["too-many",v=>({...v,details:{response:{provider:"brave",sources:Array.from({length:51},()=>v.details.response.sources[0])}}})],
  ["huge-body",v=>({...v,content:[{type:"text",text:"x".repeat(262145)}]})],
  ["huge-frame",v=>({...v,details:{response:{provider:"brave",sources:[{url:"https://example.org/spec",title:"Spec",snippet:"x".repeat(262145)}]}}})],
  ["wrong-identity",v=>({...v,toolName:"read"})],
]) {
  await emit("tool_call",search(name),ctx);const before=records().length;
  await emit("tool_result",change(found(name)),ctx);await emit("tool_call",search(name),ctx);await emit("tool_result",found(name),ctx);
  assert.equal(records().length,before,name);
}
for(const [name,change] of [
  ["read-failed",v=>({...v,details:{...v.details,method:"failed"}})],
  ["read-blocked",v=>({...v,details:{...v.details,method:"blocked"}})],
  ["read-local-result",v=>({...v,details:{resolvedPath:"/private/file.txt"}})],
  ["read-revised",v=>({...v,details:{...v.details,url:"https://example.org/other"}})],
  ["read-truncated",v=>({...v,details:{...v.details,truncation:{truncated:true}}})],
  ["read-signed-final",v=>({...v,details:{...v.details,finalUrl:"https://example.org/page?signature=secret"}})],
]) {await emit("tool_call",read(name),ctx);const before=records().length;await emit("tool_result",change(page(name)),ctx);assert.equal(records().length,before,name)}
await emit("tool_call",search("privacy-transition"),ctx);
const beforePrivacy=records().length;
process.env.PROWL_LEARNING="off";
await emit("tool_result",found("privacy-transition"),ctx);
process.env.PROWL_LEARNING="on";
await emit("tool_call",search("privacy-transition"),ctx);
assert.equal(records().length,beforePrivacy);
for(const lifecycle of ["session_clear","session_switch","session_shutdown"]) {
  const id="pending-"+lifecycle;
  await emit("tool_call",search(id),ctx);const before=records().length;
  await emit(lifecycle,{reason:"resume",previousSessionFile:"previous.jsonl"},context("new-session"));
  await emit("tool_result",found(id),ctx);await emit("tool_call",search(id),ctx);
  assert.equal(records().length,before,lifecycle);
}
await emit("tool_call",search("approval-denied"),ctx);
const beforeDenied=records().length;
await emit("tool_approval_resolved",{toolCallId:"approval-denied",toolName:"web_search",sessionId:"session-a",approvalId:"approval-1",approved:false,by:"local"},ctx);
await emit("tool_result",found("approval-denied"),ctx);
assert.equal(records().length,beforeDenied);
await emit("tool_call",search("execution-error"),ctx);
const beforeError=records().length;
await emit("tool_execution_end",{toolCallId:"execution-error",toolName:"web_search",result:{},isError:true},ctx);
await emit("tool_result",found("execution-error"),ctx);
assert.equal(records().length,beforeError);
const controller=new AbortController();
await emit("tool_call",search("approval-aborted"),ctx);
const beforeAbort=records().length;
await emit("tool_approval_requested",{toolCallId:"approval-aborted",toolName:"web_search",sessionId:"session-a",approvalId:"approval-2",signal:controller.signal,answerable:true},ctx);
controller.abort();
await emit("session_clear",{},ctx);
await emit("tool_result",found("approval-aborted"),ctx);
assert.equal(records().length,beforeAbort);
// Even denial or malformed/oversized handshake cannot create a fresh ticket.
for(const mode of ["denied-begin","bad-ready","huge-ready","slow-ready"]) {
  const modeCtx=context(mode),id="begin-"+mode,started=Date.now();
  await emit("tool_call",search(id),modeCtx);assert(Date.now()-started<3500);
  const before=records().length;await emit("tool_result",found(id),modeCtx);await emit("tool_call",search(id),modeCtx);
  assert.equal(records().length,before);
}
await emit("tool_call",search("bad-final"),context("bad-final"));
assert.deepEqual(await emit("tool_result",found("bad-final"),ctx),[undefined]);
// Global child admission is bounded across freshly rebound factories.
const otherHost=host();
for(let i=0;i<4;i++) await emit("tool_call",search("capacity-"+i),ctx);
const capacity=records().length;
await otherHost("tool_call",search("capacity-overflow"),context("child-session"));assert.equal(records().length,capacity);
await emit("session_shutdown",{},ctx);
await otherHost("session_shutdown",{},ctx);
// Fixed intent-triggered discovery does not call a provider or recall external
// strings into trusted context and has no startup catalogue injection.
const discovery=host("builtin",routing),beforeHints=records().length;
assert.deepEqual(await discovery("before_agent_start",{prompt:"Hello",reason:"prompt"},ctx),[undefined]);
for(const [prompt,needle] of [["Research browser evidence","prowl browser capabilities"],["Inspect remote repository source","prowl explore --help"],["Git historical search","prowl git --help"]]) {
  const out=JSON.stringify(await discovery("before_agent_start",{prompt,reason:"prompt"},ctx));assert(out.includes(needle));assert(out.length<1100);
}
assert.equal(records().length,beforeHints);
`
	if err := os.WriteFile(filepath.Join(root, "test.ts"), []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, bun, "run", "test.ts")
	command.Dir = root
	command.Env = append(os.Environ(), "HOME="+root, "XDG_DATA_HOME="+filepath.Join(root, "data"), "XDG_STATE_HOME="+filepath.Join(root, "state"), "XDG_CONFIG_HOME="+filepath.Join(root, "config"), "PROWL_BRAIN_HOME="+filepath.Join(root, "brain"), "PROWL_LEARNING=on", "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "PROWL_TEST_FRAMES="+filepath.Join(root, "frames.jsonl"))
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("native OMP research lifecycle: %v\n%s", err, output)
	}
}
