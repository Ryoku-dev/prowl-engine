package browser

import (
	"context"
	"errors"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	jsonv2 "github.com/go-json-experiment/json"
)

type obscuraDOMFixture struct{ matches string }

func (f obscuraDOMFixture) Execute(_ context.Context, method string, _ any, result any) error {
	var response string
	switch method {
	case "Runtime.evaluate":
		response = `{"result":{"type":"undefined"}}`
	case "DOM.getDocument":
		response = `{"root":{"nodeId":0,"nodeType":9,"nodeName":"#document","localName":"","nodeValue":""}}`
	case "DOM.querySelectorAll":
		response = `{"nodeIds":` + f.matches + `}`
	case "DOM.describeNode":
		response = `{"node":{"nodeId":7,"nodeType":1,"nodeName":"INPUT","localName":"input","nodeValue":"","attributes":["id","field"]}}`
	default:
		return errors.New("unexpected CDP method in isolated DOM fixture")
	}
	return jsonv2.Unmarshal([]byte(response), result)
}

func TestObscuraReadyQueryAcceptsDocumentNodeZeroWithoutFrameCache(t *testing.T) {
	ctx := cdp.WithExecutor(context.Background(), obscuraDOMFixture{matches: "[7]"})
	node, ready, err := obscuraQueryNode(ctx, "#field", WaitReady)
	if err != nil || !ready || node == nil || node.NodeID != 7 {
		t.Fatalf("valid zero-root document cannot be acted on: %+v %v %v", node, ready, err)
	}
	ctx = cdp.WithExecutor(context.Background(), obscuraDOMFixture{matches: "[7,8]"})
	if _, _, err := obscuraQueryNode(ctx, ".ambiguous", WaitReady); err == nil {
		t.Fatal("ambiguous selector selected an arbitrary action target")
	}
	ctx = cdp.WithExecutor(context.Background(), obscuraDOMFixture{matches: "[]"})
	if _, ready, err := obscuraQueryNode(ctx, "#missing", WaitReady); err != nil || ready {
		t.Fatalf("missing element was reported ready: %v %v", ready, err)
	}
	if _, ready, err := obscuraQueryNode(ctx, "#missing", WaitHidden); err != nil || !ready {
		t.Fatalf("missing element not reported hidden: %v %v", ready, err)
	}
}
