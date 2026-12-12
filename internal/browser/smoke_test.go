package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/netpolicy"
)

// This test is opt-in, uses only an explicitly selected existing executable,
// creates isolated local fixtures, and never installs or downloads a runtime.
func TestRuntimeSmoke(t *testing.T) {
	executable := os.Getenv("PROWL_BROWSER_SMOKE_EXECUTABLE")
	if executable == "" {
		t.Skip("set PROWL_BROWSER_SMOKE_EXECUTABLE and PROWL_BROWSER_SMOKE_BACKEND for an explicit real-runtime smoke")
	}
	backend := Backend(os.Getenv("PROWL_BROWSER_SMOKE_BACKEND"))
	if backend != Chromium && backend != Obscura {
		t.Fatal("explicit PROWL_BROWSER_SMOKE_BACKEND=chromium|obscura required")
	}
	cancelReached := make(chan struct{}, 1)
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/failed" {
			http.Error(w, "fixture failure", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/cancel" {
			select {
			case cancelReached <- struct{}{}:
			default:
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>Isolated browser fixture</title></head><body>
<label for="field">Text</label><input id="field" value="before"><button id="go" type="button">Apply</button><output id="value"></output><output id="key"></output><output id="state"></output>
<script>
const field=document.getElementById('field');
field.addEventListener('input',()=>{document.getElementById('value').textContent=field.value;});
field.addEventListener('keydown',(e)=>{if(e.key==='Enter'){e.preventDefault();document.getElementById('key').textContent='key-ok';}});
document.getElementById('go').addEventListener('click',()=>{
 const state=document.getElementById('state');state.textContent='clicked-ok';state.setAttribute('data-ready','yes');
 console.log('fixture-geometry',JSON.stringify({rect:state.getBoundingClientRect(),rects:state.getClientRects().length,body:document.body.getBoundingClientRect(),root:document.documentElement.getBoundingClientRect(),button:document.getElementById('go').getBoundingClientRect(),display:getComputedStyle(state).display,visibility:getComputedStyle(state).visibility}));
});
console.error('fixture-console-error');fetch('/failed').catch(()=>{}).finally(()=>{document.getElementById('state').setAttribute('data-network','ready');});
</script></body></html>`)
	}))
	defer fixture.Close()
	root := t.TempDir()
	service, err := New(Config{Backend: backend, Executable: executable, TempDir: root, Policy: netpolicy.Policy{AllowPrivate: true}, Limits: Limits{Timeout: 20 * time.Second, ActionTimeout: 2 * time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	value := `new & ' \ text`
	pageStateWait := WaitVisible
	if backend == Obscura {
		// Obscura 0.2.7 can expose updated inline output DOM with zero
		// layout geometry. Assert real DOM readiness, not fabricated pixels.
		pageStateWait = WaitReady
	}
	snapshot, err := service.Run(context.Background(), Request{
		URL:           fixture.URL,
		Authorization: Authorization{AllowStateChanges: true},
		Actions: []Action{
			{Kind: Fill, Selector: "#field", Value: value},
			{Kind: Press, Selector: "#field", Key: "Enter"},
			{Kind: Click, Selector: "#go"},
			{Kind: pageStateWait, Selector: `#state[data-ready="yes"]`},
			{Kind: WaitReady, Selector: `#state[data-network="ready"]`},
		},
		Screenshot: true, Accessibility: true,
	})
	if err != nil {
		t.Fatalf("runtime smoke: %v; capability=%+v events=%+v partial DOM=%s", err, snapshot.Capability, snapshot.Events, snapshot.RawHTML)
	}
	if snapshot.Title != "Isolated browser fixture" || !strings.Contains(snapshot.Text, value) || !strings.Contains(snapshot.Text, "clicked-ok") || !strings.Contains(snapshot.Text, "key-ok") {
		t.Fatalf("actions did not affect page: %q", snapshot.Text)
	}
	if snapshot.CompletedActions != 5 || !snapshot.Capability.Validated || snapshot.Capability.Version == "" {
		t.Fatalf("incomplete runtime capability: %+v", snapshot.Capability)
	}
	if snapshot.RawHTML == "" || snapshot.RawSHA256 != digest(snapshot.RawHTML) || snapshot.TextSHA256 != digest(snapshot.Text) || snapshot.Source.Trust != "external" {
		t.Fatal("snapshot metadata does not describe actual content")
	}
	if len(snapshot.Accessibility) == 0 {
		t.Fatal("no accessibility nodes")
	}
	if _, err := png.DecodeConfig(bytes.NewReader(snapshot.PNG)); err != nil {
		t.Fatalf("invalid screenshot: %v", err)
	}
	console, network := false, false
	for _, event := range snapshot.Events {
		if strings.Contains(event.Message, "fixture-console-error") {
			console = true
		}
		if event.Kind == "network_error" && event.Status == http.StatusServiceUnavailable {
			network = true
		}
	}
	if !console || !network || snapshot.Coverage.Complete {
		t.Fatalf("missing console/network evidence: %+v", snapshot.Events)
	}
	assertProfilesRemoved(t, root)

	// Cancel once a real page request is in flight, then require complete
	// process/proxy/profile cleanup before Run returns.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	go func() {
		select {
		case <-cancelReached:
			cancel()
		case <-ctx.Done():
		}
	}()
	_, err = service.Run(ctx, Request{URL: fixture.URL + "/cancel", Actions: []Action{{Kind: WaitDelay, Delay: 2 * time.Second}}})
	cancel()
	if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled runtime: %v", err)
	}
	assertProfilesRemoved(t, root)
	_, err = service.Run(context.Background(), Request{URL: fixture.URL, Actions: []Action{{Kind: WaitVisible, Selector: "#never-present"}}})
	if err == nil {
		t.Fatal("missing selector wait succeeded")
	}
	assertProfilesRemoved(t, root)
	t.Logf("backend=%s version=%s CDP=%s fidelity=%s", backend, snapshot.Capability.Version, snapshot.Capability.Product, snapshot.Capability.Fidelity)
}

func assertProfilesRemoved(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("browser left private profile artifacts under %s", path)
	}
}
