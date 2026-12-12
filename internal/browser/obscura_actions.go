package browser

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// Obscura does not populate chromedp's Chromium-specific frame/node event
// cache reliably. Query the owned page through actual CDP methods instead of
// waiting for that cache to become ready. This is not a synthetic DOM fallback.
func obscuraWaitNode(ctx context.Context, selector string, kind ActionKind) (*cdp.Node, error) {
	var selected *cdp.Node
	err := chromedp.Run(ctx, chromedp.ActionFunc(func(c context.Context) error {
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			node, ready, err := obscuraQueryNode(c, selector, kind)
			if err != nil {
				return err
			}
			if ready {
				selected = node
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
		}
	}))
	return selected, err
}

func obscuraQueryNode(ctx context.Context, selector string, kind ActionKind) (*cdp.Node, bool, error) {
	// DOM-only CDP queries need not advance Obscura's JS promise jobs. Await a
	// fixed microtask barrier so real pending fetch/event handlers can run.
	_, exception, err := runtime.Evaluate("Promise.resolve()").WithAwaitPromise(true).WithReturnByValue(true).Do(ctx)
	if err != nil {
		return nil, false, unsupported(Obscura, "DOM readiness", err)
	}
	if exception != nil {
		return nil, false, unsupported(Obscura, "DOM readiness", exception)
	}
	root, err := dom.GetDocument().WithDepth(0).Do(ctx)
	if err != nil {
		return nil, false, unsupported(Obscura, "DOM query", err)
	}
	// Obscura's document is valid arena node zero, not a missing-node sentinel.
	if root == nil {
		return nil, false, unsupported(Obscura, "DOM query", errors.New("backend returned no document node"))
	}
	ids, err := dom.QuerySelectorAll(root.NodeID, selector).Do(ctx)
	if err != nil {
		return nil, false, unsupported(Obscura, "CSS query", err)
	}
	if len(ids) > 1 {
		return nil, false, errors.New("action requires exactly one CSS match")
	}
	if len(ids) == 0 {
		return nil, kind == WaitHidden, nil
	}
	node, err := dom.DescribeNode().WithNodeID(ids[0]).Do(ctx)
	if err != nil {
		return nil, false, unsupported(Obscura, "DOM node", err)
	}
	if node == nil {
		return nil, false, unsupported(Obscura, "DOM node", errors.New("backend returned no selected node"))
	}
	if kind == WaitReady {
		return node, true, nil
	}
	// Obscura's CDP box methods can substitute default geometry. Inspect the
	// engine's actual DOM visibility instead; never use those fallback quads
	// as proof of visibility or for pointer hit testing.
	object, err := dom.ResolveNode().WithNodeID(node.NodeID).Do(ctx)
	if err != nil {
		return nil, false, unsupported(Obscura, "element visibility", err)
	}
	if object == nil || object.ObjectID == "" {
		return nil, false, unsupported(Obscura, "element visibility", errors.New("backend could not resolve selected element"))
	}
	defer runtime.ReleaseObject(object.ObjectID).Do(ctx)
	value, exception, err := runtime.CallFunctionOn(`function() { const s = getComputedStyle(this); if (s.display === "none" || s.visibility === "hidden" || s.visibility === "collapse") return false; const r = this.getBoundingClientRect(); return r.width > 0 && r.height > 0; }`).WithObjectID(object.ObjectID).WithReturnByValue(true).Do(ctx)
	if err != nil {
		return nil, false, unsupported(Obscura, "element visibility", err)
	}
	if exception != nil {
		return nil, false, unsupported(Obscura, "element visibility", exception)
	}
	var visible bool
	if value == nil || json.Unmarshal(value.Value, &visible) != nil {
		return nil, false, unsupported(Obscura, "element visibility", errors.New("backend returned no visibility value"))
	}
	return node, (kind == WaitHidden) != visible, nil
}

func obscuraClick(ctx context.Context, nodeID cdp.NodeID) error {
	return chromedp.Run(ctx, chromedp.ActionFunc(func(c context.Context) error {
		object, err := dom.ResolveNode().WithNodeID(nodeID).Do(c)
		if err != nil {
			return unsupported(Obscura, "click", err)
		}
		if object == nil || object.ObjectID == "" {
			return unsupported(Obscura, "click", errors.New("backend could not resolve click element"))
		}
		defer runtime.ReleaseObject(object.ObjectID).Do(c)
		value, exception, err := runtime.CallFunctionOn(`function() { if (this.disabled) throw new Error("click control is disabled"); if (typeof this.click !== "function") throw new Error("element does not support semantic activation"); this.click(); return true; }`).WithObjectID(object.ObjectID).WithReturnByValue(true).Do(c)
		if err != nil {
			return unsupported(Obscura, "click", err)
		}
		if exception != nil {
			return unsupported(Obscura, "click", exception)
		}
		var activated bool
		if value == nil || json.Unmarshal(value.Value, &activated) != nil || !activated {
			return unsupported(Obscura, "click", errors.New("backend did not complete semantic activation"))
		}
		return nil
	}))
}
