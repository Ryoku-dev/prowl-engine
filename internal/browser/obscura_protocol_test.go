package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/chromedp"
	jsonv2 "github.com/go-json-experiment/json"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

func TestObscuraOptionalNullDoesNotLosePausedRequest(t *testing.T) {
	original := []byte(`{"method":"Fetch.requestPaused","sessionId":"session","params":{"requestId":"paused-1","request":{"url":"https://example.com/","method":"GET","headers":{}},"frameId":"frame","resourceType":"Document","responseErrorReason":null}}`)
	normalized, err := normalizeObscuraEvent(original)
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Session string          `json:"sessionId"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(normalized, &envelope); err != nil {
		t.Fatal(err)
	}
	var paused fetch.EventRequestPaused
	if err := jsonv2.Unmarshal(envelope.Params, &paused, chromedp.DefaultUnmarshalOptions); err != nil {
		t.Fatalf("paused event still cannot reach interception: %v", err)
	}
	if envelope.Session != "session" || paused.RequestID != "paused-1" || paused.Request.URL != "https://example.com/" || paused.ResponseErrorReason != "" {
		t.Fatalf("changed event identity: %+v", paused)
	}
	for _, original := range []string{
		`{"method":"Fetch.requestPaused","params":{"responseErrorReason":"BlockedByClient"}}`,
		`{"method":"Fetch.requestPaused","params":{"responseErrorReason":"FutureReason"}}`,
		`{"method":"Other.event","params":{"responseErrorReason":null}}`,
		`{"id":1,"result":{"responseErrorReason":null}}`,
	} {
		got, err := normalizeObscuraEvent([]byte(original))
		if err != nil || string(got) != original {
			t.Fatalf("normalized unrelated protocol value: %s, %v", got, err)
		}
	}
}

func TestAccessibilityIgnoresUnusedNewProtocolEnums(t *testing.T) {
	var response struct {
		Nodes []*axWireNode `json:"nodes"`
	}
	data := []byte(`{"nodes":[{"nodeId":"root","role":{"type":"role","value":"RootWebArea"},"name":{"type":"string","value":"Fixture"},"ignored":true,"ignoredReasons":[{"name":"uninteresting","value":{"type":"boolean","value":true}}],"properties":[{"name":"futureProperty","value":{"type":"futureValue","value":"unused"}}]}]}`)
	if err := jsonv2.Unmarshal(data, &response, chromedp.DefaultUnmarshalOptions); err != nil {
		t.Fatal(err)
	}
	if len(response.Nodes) != 1 || response.Nodes[0].NodeID != "root" || axString(response.Nodes[0].Name) != "Fixture" || !response.Nodes[0].Ignored {
		t.Fatalf("accessibility data lost: %+v", response.Nodes)
	}
}

func TestObscuraBridgePreservesCommandsAndJoinsCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	commands := make(chan []byte, 1)
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err = ws.Upgrade(conn); err != nil {
			return
		}
		command, _, err := wsutil.ReadClientData(conn)
		if err != nil {
			return
		}
		commands <- command
		_ = wsutil.WriteServerMessage(conn, ws.OpText, []byte(`{"method":"Fetch.requestPaused","params":{"requestId":"r","responseErrorReason":null}}`))
		_, _, _ = wsutil.ReadClientData(conn)
	}()
	endpoint, _, stop, err := startObscuraBridge(ctx, "ws://"+listener.Addr().String()+"/devtools/browser")
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	client, _, _, err := ws.Dial(ctx, endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	command := []byte(`{"id":7,"method":"Fetch.continueRequest","params":{"requestId":"r"}}`)
	if err := wsutil.WriteClientMessage(client, ws.OpText, command); err != nil {
		t.Fatal(err)
	}
	message, _, err := wsutil.ReadServerData(client)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(message, []byte("responseErrorReason")) {
		t.Fatalf("null enum was forwarded: %s", message)
	}
	select {
	case got := <-commands:
		if !bytes.Equal(got, command) {
			t.Fatalf("command changed: %s", got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	stop()
	select {
	case <-serverDone:
	case <-time.After(time.Second):
		t.Fatal("bridge left upstream connection alive")
	}
}
