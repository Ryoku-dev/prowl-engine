package browser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/chromedp/cdproto/accessibility"
	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/go-json-experiment/json/jsontext"
	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/netpolicy"
)

// Run creates exactly one isolated session. It never attaches to a real user
// tab and returns only after process, proxy and profile cleanup. An error may
// accompany partial diagnostics, but never fabricated successful page content.
func (s *Service) Run(parent context.Context, request Request) (result Snapshot, resultErr error) {
	l := s.config.Limits
	if err := validateRequest(request, l); err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(parent, l.Timeout)
	defer cancel()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return result, ErrClosed
	}
	s.next++
	id := s.next
	s.active[id] = cancel
	s.wg.Add(1)
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.active, id); s.mu.Unlock(); s.wg.Done() }()
	select {
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	case <-ctx.Done():
		return result, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	origin, err := url.Parse(request.URL)
	if err != nil {
		return result, err
	}
	if err = netpolicy.ValidateURL(ctx, origin, s.config.Policy); err != nil {
		return result, err
	}
	executable, err := resolveExecutable(s.config)
	if err != nil {
		return result, err
	}
	result.Capability = s.Capabilities()
	profile, err := os.MkdirTemp(s.config.TempDir, "prowl-browser-")
	if err != nil {
		return result, err
	}
	defer func() {
		if err := os.RemoveAll(profile); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("browser profile cleanup: %w", err))
		}
	}()
	budget := &networkBudget{maxBytes: l.MaxNetworkBytes, maxRequests: l.MaxRequests, cancel: cancel}
	proxy, err := startProxy(ctx, s.config.Policy, origin, request.Authorization.AllowStateChanges, budget)
	if err != nil {
		return result, err
	}
	defer func() { cancel(); proxy.close() }()
	// Prefer an explicit budget error over its induced context cancellation.
	defer func() {
		if err := budget.err(); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
		result.NetworkBytes = budget.bytes.Load()
		result.NetworkRequests = int(budget.requests.Load())
	}()
	process, err := launchBrowser(ctx, s.config, executable, profile, proxy.address())
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, err
	}
	defer func() { cancel(); process.close() }()
	proxy.denyPort(process.controlPort)
	if process.bridgePort != 0 {
		proxy.denyPort(process.bridgePort)
	}
	result.Capability.Version = process.version
	tab := process.ctx
	events := &eventLog{limit: l.MaxEvents}
	stopInterception := intercept(tab, origin, s.config.Policy, request.Authorization, l, budget, events)
	defer stopInterception()
	defer func() { result.Events, result.EventsDropped = events.snapshot() }()
	err = chromedp.Run(tab,
		chromedp.ActionFunc(func(c context.Context) error {
			protocol, product, revision, _, _, err := cdpbrowser.GetVersion().Do(c)
			if err != nil {
				return unsupported(s.config.Backend, "version", err)
			}
			result.Capability.Protocol, result.Capability.Product, result.Capability.Revision = protocol, product, revision
			if s.config.Backend == Chromium {
				result.Capability.Version = product
			}
			return nil
		}),
		chromedp.ActionFunc(func(c context.Context) error {
			if err := network.Enable().Do(c); err != nil {
				return unsupported(s.config.Backend, "network", err)
			}
			if err := fetch.Enable().Do(c); err != nil {
				return unsupported(s.config.Backend, "request interception", err)
			}
			// Obscura has no real ServiceWorker bypass command and acknowledges
			// download behavior without implementing it. Its fresh single-
			// connection engine has no download API exposed by this adapter.
			// Do not claim those acknowledgements validate Chromium semantics.
			if s.config.Backend == Chromium {
				if err := network.SetBypassServiceWorker(true).Do(c); err != nil {
					return unsupported(s.config.Backend, "service worker isolation", err)
				}
				if err := cdpbrowser.SetDownloadBehavior(cdpbrowser.SetDownloadBehaviorBehaviorDeny).Do(c); err != nil {
					return unsupported(s.config.Backend, "download denial", err)
				}
			}
			return nil
		}),
	)
	if err != nil {
		return result, err
	}
	// Always override candidates with the capabilities actually exercised.
	result.Capability.Operations = []string{"read", "render", "snapshot", "wait"}
	if err = chromedp.Run(tab, chromedp.EmulateViewport(int64(l.Width), int64(l.Height)), chromedp.Navigate(request.URL)); err != nil {
		return result, fmt.Errorf("browser navigation: %w", err)
	}
	for i, action := range request.Actions {
		actionCtx, actionCancel := context.WithTimeout(tab, l.ActionTimeout)
		err = runAction(actionCtx, action, s.config.Backend)
		actionCancel()
		if err != nil {
			// Preserve bounded real page diagnostics on action failure, without
			// claiming successful coverage or retaining failed observations.
			diagnosticCtx, stopDiagnostics := context.WithTimeout(tab, min(l.ActionTimeout, time.Second))
			_ = captureDOM(diagnosticCtx, l.MaxSnapshotBytes, &result)
			stopDiagnostics()
			return result, fmt.Errorf("browser action %d (%s): %w", i, action.Kind, err)
		}
		result.CompletedActions++
		if action.Kind == Click || action.Kind == Fill || action.Kind == Press {
			result.Capability.Operations = appendUnique(result.Capability.Operations, string(action.Kind))
		}
	}
	if err = captureDOM(tab, l.MaxSnapshotBytes, &result); err != nil {
		return result, unsupported(s.config.Backend, "snapshot", err)
	}
	finalURL, err := url.Parse(result.URL)
	if err != nil {
		return result, err
	}
	if err = checkDestination(ctx, finalURL, origin, s.config.Policy); err != nil {
		return result, fmt.Errorf("browser final URL: %w", err)
	}
	canonical, err := netpolicy.CanonicalURL(finalURL)
	if err != nil {
		return result, err
	}
	result.FetchedAt = time.Now().UTC()
	result.RawSHA256, result.TextSHA256 = digest(result.RawHTML), digest(result.Text)
	result.Source = evidence.Source{Kind: "browser", URI: canonical, SHA256: result.RawSHA256, Trust: "external"}
	result.Coverage = evidence.Coverage{Complete: true, Scope: []string{canonical + " (top-level rendered DOM; no shadow roots or cross-origin frame contents)"}, Scanned: 1, Matched: 1}
	if request.Accessibility {
		if err = captureAX(tab, s.config.Backend, l.MaxAXNodes, &result); err != nil {
			return result, unsupported(s.config.Backend, "accessibility", err)
		}
		result.Capability.Operations = appendUnique(result.Capability.Operations, "accessibility")
	}
	if request.Screenshot {
		err = chromedp.Run(tab, chromedp.ActionFunc(func(c context.Context) error {
			png, err := page.CaptureScreenshot().WithFormat(page.CaptureScreenshotFormatPng).WithClip(&page.Viewport{X: 0, Y: 0, Width: float64(l.Width), Height: float64(l.Height), Scale: 1}).WithCaptureBeyondViewport(false).Do(c)
			if err != nil {
				return err
			}
			if len(png) > l.MaxScreenshotBytes {
				return fmt.Errorf("%w: screenshot bytes", ErrLimit)
			}
			if len(png) < 8 || string(png[:8]) != "\x89PNG\r\n\x1a\n" {
				return errors.New("backend returned no PNG screenshot")
			}
			result.PNG = png
			return nil
		}))
		if err != nil {
			return result, unsupported(s.config.Backend, "screenshot", err)
		}
		result.Capability.Operations = appendUnique(result.Capability.Operations, "screenshot")
	}
	if events.hasNetworkFailure() {
		result.Coverage.Complete = false
		result.Coverage.Reason = "one or more browser requests failed or were denied; inspect events"
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	result.Capability.Validated = true
	return result, nil
}

func unsupported(backend Backend, operation string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrLimit) {
		return err
	}
	return &CapabilityError{backend, operation, err.Error()}
}
func appendUnique(values []string, value string) []string {
	for _, v := range values {
		if v == value {
			return values
		}
	}
	return append(values, value)
}
func digest(value string) string {
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:])
}

func keyValue(name string) (string, bool) {
	switch name {
	case "Enter":
		return kb.Enter, true
	case "Tab":
		return kb.Tab, true
	case "Escape":
		return kb.Escape, true
	case "Space":
		return " ", true
	case "Backspace":
		return kb.Backspace, true
	case "Delete":
		return kb.Delete, true
	case "ArrowUp":
		return kb.ArrowUp, true
	case "ArrowDown":
		return kb.ArrowDown, true
	case "ArrowLeft":
		return kb.ArrowLeft, true
	case "ArrowRight":
		return kb.ArrowRight, true
	case "Home":
		return kb.Home, true
	case "End":
		return kb.End, true
	}
	return "", false
}

func runAction(ctx context.Context, a Action, backend Backend) error {
	switch a.Kind {
	case Click, Fill, Press:
		var nodes []*cdp.Node
		if backend == Obscura {
			node, err := obscuraWaitNode(ctx, a.Selector, WaitVisible)
			if err != nil {
				return err
			}
			nodes = []*cdp.Node{node}
		} else if err := chromedp.Run(ctx, chromedp.Nodes(a.Selector, &nodes, chromedp.ByQueryAll, chromedp.NodeVisible)); err != nil {
			return err
		}
		if len(nodes) != 1 {
			return errors.New("action requires exactly one CSS match")
		}
		node := nodes[0]
		node.RLock()
		tag := strings.ToLower(node.NodeName)
		typ := ""
		for i := 0; i+1 < len(node.Attributes); i += 2 {
			if strings.EqualFold(node.Attributes[i], "type") {
				typ = strings.ToLower(node.Attributes[i+1])
			}
		}
		node.RUnlock()
		if tag == "input" && typ == "file" {
			return fmt.Errorf("%w: file input interactions", ErrUnsupported)
		}
		if a.Kind == Click {
			if backend == Obscura {
				return obscuraClick(ctx, node.NodeID)
			}
			return chromedp.Run(ctx, chromedp.MouseClickNode(node))
		}
		if a.Kind == Fill {
			if err := validateFillTarget(tag, typ); err != nil {
				return err
			}
		}
		return chromedp.Run(ctx, chromedp.ActionFunc(func(c context.Context) error {
			if err := dom.Focus().WithNodeID(node.NodeID).Do(c); err != nil {
				return err
			}
			if a.Kind == Press {
				key, _ := keyValue(a.Key)
				return chromedp.KeyEvent(key).Do(c)
			}
			value, _ := json.Marshal(a.Value)
			object, err := dom.ResolveNode().WithNodeID(node.NodeID).Do(c)
			if err != nil {
				return err
			}
			if object == nil || object.ObjectID == "" {
				return errors.New("backend could not resolve fill control")
			}
			defer runtime.ReleaseObject(object.ObjectID).Do(c)
			setter := `const prototype = this.localName === "textarea" ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype; Object.getOwnPropertyDescriptor(prototype, "value").set.call(this, value);`
			if backend == Obscura {
				setter = `this.value = value;`
			}
			// Fixed adapter function with separately encoded arguments. Fill
			// is a semantic value replacement plus input/change events, not
			// a user-programmable evaluator or a file-upload shortcut.
			function := `function(value) { if (this.disabled || this.readOnly) throw new Error("fill control is disabled or readonly"); ` + setter + ` this.dispatchEvent(new Event("input",{bubbles:true,composed:true})); this.dispatchEvent(new Event("change",{bubbles:true})); return this.value; }`
			actual, exception, err := runtime.CallFunctionOn(function).WithObjectID(object.ObjectID).WithArguments([]*runtime.CallArgument{{Value: jsontext.Value(value)}}).WithReturnByValue(true).Do(c)
			if err != nil {
				return err
			}
			if exception != nil {
				return exception
			}
			var text string
			if actual == nil || json.Unmarshal(actual.Value, &text) != nil || text != a.Value {
				return errors.New("fill did not set the exact requested text")
			}
			return nil
		}))
	case WaitVisible, WaitReady, WaitHidden:
		if backend == Obscura {
			_, err := obscuraWaitNode(ctx, a.Selector, a.Kind)
			return err
		}
		switch a.Kind {
		case WaitVisible:
			return chromedp.Run(ctx, chromedp.WaitVisible(a.Selector, chromedp.ByQuery))
		case WaitReady:
			return chromedp.Run(ctx, chromedp.WaitReady(a.Selector, chromedp.ByQuery))
		default:
			return chromedp.Run(ctx, chromedp.WaitNotVisible(a.Selector, chromedp.ByQuery))
		}
	case WaitDelay:
		timer := time.NewTimer(a.Delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
	return ErrUnsupported
}

func validateFillTarget(tag, typ string) error {
	if tag == "textarea" {
		return nil
	}
	if tag == "input" {
		switch typ {
		case "", "text", "search", "email", "tel", "url", "password", "number":
			return nil
		}
	}
	return fmt.Errorf("%w: fill requires a text input or textarea", ErrUnsupported)
}

func captureDOM(ctx context.Context, maxBytes int, result *Snapshot) error {
	return chromedp.Run(ctx, chromedp.ActionFunc(func(c context.Context) error {
		tree, err := page.GetFrameTree().Do(c)
		if err != nil {
			return err
		}
		world, err := page.CreateIsolatedWorld(tree.Frame.ID).WithWorldName("prowl-read").Do(c)
		if err != nil {
			return err
		}
		// A fixed, isolated-world expression only. Bounded before transmission;
		// never expose runtime.Evaluate to a caller or interpolate page input.
		expression := fmt.Sprintf(`(() => { if (location.protocol !== "http:" && location.protocol !== "https:") throw new Error("unsupported page URL"); const h = document.documentElement ? document.documentElement.outerHTML : ""; const t = document.body ? document.body.innerText : ""; const u = location.href; const title = document.title; if (h.length + t.length + u.length + title.length > %d) throw new Error("snapshot size limit exceeded"); return {html:h,text:t,url:u,title:title}; })()`, maxBytes)
		object, exception, err := runtime.Evaluate(expression).WithContextID(world).WithReturnByValue(true).Do(c)
		if err != nil {
			return err
		}
		if exception != nil {
			if strings.Contains(exception.Error(), "snapshot size limit") {
				return fmt.Errorf("%w: DOM bytes", ErrLimit)
			}
			return errors.New(exception.Error())
		}
		if object == nil || len(object.Value) > maxBytes*6+1024 {
			return fmt.Errorf("%w: encoded DOM", ErrLimit)
		}
		var data struct {
			HTML  string `json:"html"`
			Text  string `json:"text"`
			URL   string `json:"url"`
			Title string `json:"title"`
		}
		if err = json.Unmarshal(object.Value, &data); err != nil {
			return err
		}
		if len(data.HTML)+len(data.Text)+len(data.URL)+len(data.Title) > maxBytes {
			return fmt.Errorf("%w: DOM bytes", ErrLimit)
		}
		result.RawHTML, result.Text, result.URL, result.Title = data.HTML, strings.Join(strings.Fields(data.Text), " "), data.URL, data.Title
		return nil
	}))
}

// Decode only fields we consume. Browser versions can extend ignoredReasons,
// properties and enum values independently of the installed cdproto snapshot.
type axWireValue struct {
	Value json.RawMessage `json:"value"`
}
type axWireNode struct {
	NodeID   string       `json:"nodeId"`
	ParentID string       `json:"parentId"`
	ChildIDs []string     `json:"childIds"`
	Role     *axWireValue `json:"role"`
	Name     *axWireValue `json:"name"`
	Ignored  bool         `json:"ignored"`
}

func captureAX(ctx context.Context, backend Backend, limit int, result *Snapshot) error {
	return chromedp.Run(ctx, chromedp.ActionFunc(func(c context.Context) error {
		if err := accessibility.Enable().Do(c); err != nil {
			return err
		}
		var queue []*axWireNode
		if backend == Obscura {
			var response struct {
				Nodes []*axWireNode `json:"nodes"`
			}
			if err := cdp.Execute(c, accessibility.CommandGetFullAXTree, accessibility.GetFullAXTree(), &response); err != nil {
				return err
			}
			queue = response.Nodes
			if len(queue) > limit {
				return fmt.Errorf("%w: accessibility nodes", ErrLimit)
			}
		} else {
			var response struct {
				Node *axWireNode `json:"node"`
			}
			if err := cdp.Execute(c, accessibility.CommandGetRootAXNode, accessibility.GetRootAXNode(), &response); err != nil {
				return err
			}
			if response.Node == nil {
				return errors.New("backend returned no accessibility root")
			}
			queue = []*axWireNode{response.Node}
		}
		if len(queue) == 0 {
			return errors.New("backend returned an empty accessibility tree")
		}
		seen := make(map[string]bool)
		totalBytes := 0
		for len(queue) > 0 {
			node := queue[0]
			queue = queue[1:]
			if node == nil || node.NodeID == "" {
				return errors.New("backend returned an invalid accessibility node")
			}
			if seen[node.NodeID] {
				continue
			}
			seen[node.NodeID] = true
			if len(seen) > limit {
				return fmt.Errorf("%w: accessibility nodes", ErrLimit)
			}
			entry := AXNode{ID: node.NodeID, Parent: node.ParentID, Role: axString(node.Role), Name: axString(node.Name), Ignored: node.Ignored}
			totalBytes += len(entry.ID) + len(entry.Parent) + len(entry.Role) + len(entry.Name)
			if totalBytes > 1<<20 {
				return fmt.Errorf("%w: accessibility text bytes", ErrLimit)
			}
			result.Accessibility = append(result.Accessibility, entry)
			if backend != Obscura && len(node.ChildIDs) > 0 {
				var response struct {
					Nodes []*axWireNode `json:"nodes"`
				}
				if err := cdp.Execute(c, accessibility.CommandGetChildAXNodes, accessibility.GetChildAXNodes(accessibility.NodeID(node.NodeID)), &response); err != nil {
					return err
				}
				if len(queue)+len(response.Nodes)+len(seen) > limit {
					return fmt.Errorf("%w: accessibility nodes", ErrLimit)
				}
				queue = append(queue, response.Nodes...)
			}
		}
		return nil
	}))
}
func axString(v *axWireValue) string {
	if v == nil {
		return ""
	}
	var value string
	if json.Unmarshal(v.Value, &value) == nil {
		return value
	}
	return ""
}

type eventLog struct {
	mu             sync.Mutex
	limit          int
	events         []Event
	dropped        int
	networkFailure bool
}

func (l *eventLog) add(event Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if event.Kind == "network_error" || event.Kind == "request_denied" {
		l.networkFailure = true
	}
	if len(l.events) >= l.limit {
		l.dropped++
		return
	}
	event.URL, event.Message = clipText(event.URL, 2048), clipText(event.Message, 2048)
	l.events = append(l.events, event)
}
func (l *eventLog) snapshot() ([]Event, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Event(nil), l.events...), l.dropped
}
func (l *eventLog) hasNetworkFailure() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.networkFailure
}
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func intercept(ctx context.Context, origin *url.URL, policy netpolicy.Policy, auth Authorization, limits Limits, budget *networkBudget, log *eventLog) func() {
	guardCtx, cancel := context.WithCancel(ctx)
	queue := make(chan *fetch.EventRequestPaused, min(limits.MaxRequests, 64))
	done := make(chan struct{})
	urls := make(map[network.RequestID]string)
	// ListenTarget callbacks are synchronous; never block CDP's reader on a
	// command or DNS lookup. One bounded worker owns the paused-request queue.
	chromedp.ListenTarget(guardCtx, func(event any) {
		switch e := event.(type) {
		case *fetch.EventRequestPaused:
			select {
			case queue <- e:
			default:
				budget.fail(fmt.Errorf("%w: interception queue", ErrLimit))
			}
		case *network.EventRequestWillBeSent:
			if len(urls) < limits.MaxRequests {
				urls[e.RequestID] = e.Request.URL
			}
		case *network.EventLoadingFailed:
			log.add(Event{Kind: "network_error", URL: urls[e.RequestID], Message: e.ErrorText})
			delete(urls, e.RequestID)
		case *network.EventLoadingFinished:
			delete(urls, e.RequestID)
		case *network.EventResponseReceived:
			if e.Response.Status >= 400 {
				log.add(Event{Kind: "network_error", URL: e.Response.URL, Status: e.Response.Status, Message: "HTTP error response"})
			}
		case *runtime.EventConsoleAPICalled:
			var message strings.Builder
			for _, a := range e.Args {
				if message.Len() >= 2048 {
					break
				}
				if len(a.Value) != 0 {
					message.WriteString(clipText(string(a.Value), 2048-message.Len()))
				} else {
					message.WriteString(clipText(a.Description, 2048-message.Len()))
				}
				if message.Len() < 2048 {
					message.WriteByte(' ')
				}
			}
			log.add(Event{Kind: "console_" + string(e.Type), Message: message.String()})
		case *runtime.EventExceptionThrown:
			if e.ExceptionDetails != nil {
				log.add(Event{Kind: "exception", Message: e.ExceptionDetails.Text, URL: e.ExceptionDetails.URL})
			}
		}
	})
	go func() {
		defer close(done)
		executor := cdp.WithExecutor(guardCtx, chromedp.FromContext(ctx).Target)
		count, redirects := 0, 0
		maxRedirects := policy.MaxRedirects
		if maxRedirects == 0 {
			maxRedirects = 10
		}
		for {
			select {
			case <-guardCtx.Done():
				return
			case paused := <-queue:
				count++
				if count > limits.MaxRequests {
					budget.fail(fmt.Errorf("%w: browser requests", ErrLimit))
					return
				}
				u, err := url.Parse(paused.Request.URL)
				if err == nil {
					err = checkDestination(guardCtx, u, origin, policy)
				}
				if paused.RedirectedRequestID != "" {
					redirects++
					if redirects > maxRedirects {
						err = fmt.Errorf("%w: redirects", ErrLimit)
					}
				}
				if err == nil && !auth.AllowStateChanges && paused.Request.Method != "GET" && paused.Request.Method != "HEAD" {
					err = ErrUnauthorized
				}
				if err != nil {
					log.add(Event{Kind: "request_denied", URL: paused.Request.URL, Message: err.Error()})
					err = fetch.FailRequest(paused.RequestID, network.ErrorReasonBlockedByClient).Do(executor)
				} else {
					err = fetch.ContinueRequest(paused.RequestID).Do(executor)
				}
				if err != nil && guardCtx.Err() == nil {
					budget.fail(fmt.Errorf("browser request interception failed: %w", err))
					return
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}
