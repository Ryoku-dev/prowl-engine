package browser

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

// This is a wire compatibility bridge for our own Obscura process, not an
// attach API. No commands, responses or events are synthesized. Obscura 0.2.7
// serializes the absent optional Fetch responseErrorReason as null; cdproto
// expects an omitted enum instead. All other protocol values pass unchanged.
func normalizeObscuraEvent(data []byte) ([]byte, error) {
	if !bytes.Contains(data, []byte(`"responseErrorReason"`)) {
		return data, nil
	}
	var message map[string]json.RawMessage
	if err := json.Unmarshal(data, &message); err != nil {
		return nil, err
	}
	if string(message["method"]) != `"Fetch.requestPaused"` {
		return data, nil
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(message["params"], &params); err != nil {
		return nil, err
	}
	if !bytes.Equal(bytes.TrimSpace(params["responseErrorReason"]), []byte("null")) {
		return data, nil
	}
	delete(params, "responseErrorReason")
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	message["params"] = encoded
	return json.Marshal(message)
}

// One loopback listener, one upstream connection and one client, all bounded by
// the operation context. Stop closes both sockets and joins both forwarding
// directions, including a client which never completes its handshake.
func startObscuraBridge(parent context.Context, endpoint string) (string, int, func(), error) {
	ctx, cancel := context.WithCancel(parent)
	upstream, buffered, _, err := ws.Dial(ctx, endpoint)
	if err != nil {
		cancel()
		return "", 0, nil, errors.New("cannot connect to owned Obscura CDP endpoint")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		cancel()
		_ = upstream.Close()
		return "", 0, nil, err
	}
	var token [24]byte
	if _, err := rand.Read(token[:]); err != nil {
		cancel()
		_ = listener.Close()
		_ = upstream.Close()
		return "", 0, nil, err
	}
	path := "/" + hex.EncodeToString(token[:])
	stopIO := context.AfterFunc(ctx, func() { _ = listener.Close(); _ = upstream.Close() })
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		defer stopIO()
		defer upstream.Close()
		defer listener.Close()
		client, err := listener.Accept()
		if err != nil {
			return
		}
		defer client.Close()
		stopClient := context.AfterFunc(ctx, func() { _ = client.Close() })
		defer stopClient()
		_ = listener.Close() // Never accept another session.
		_ = client.SetDeadline(time.Now().Add(10 * time.Second))
		upgrader := ws.Upgrader{OnRequest: func(uri []byte) error {
			if string(uri) != path {
				return errors.New("unknown private CDP bridge")
			}
			return nil
		}}
		if _, err = upgrader.Upgrade(client); err != nil {
			return
		}
		deadline, _ := ctx.Deadline()
		_ = client.SetDeadline(deadline)
		_ = upstream.SetDeadline(deadline)
		clientWriter, upstreamWriter := &protocolWriter{conn: client}, &protocolWriter{conn: upstream}
		var source io.Reader = upstream
		if buffered != nil {
			source = buffered
		}
		forwardDone := make(chan struct{})
		go func() {
			defer close(forwardDone)
			defer cancel()
			_ = forwardProtocol(client, clientWriter, upstreamWriter, ws.StateServerSide, false)
		}()
		_ = forwardProtocol(source, upstreamWriter, clientWriter, ws.StateClientSide, true)
		cancel()
		// Close synchronously too: AfterFunc need not have run before joining.
		_ = client.Close()
		_ = upstream.Close()
		<-forwardDone
	}()
	stop := func() { cancel(); _ = listener.Close(); _ = upstream.Close(); <-done }
	return "ws://" + listener.Addr().String() + path, listener.Addr().(*net.TCPAddr).Port, stop, nil
}

type protocolWriter struct {
	conn net.Conn
	mu   sync.Mutex
}

func (w *protocolWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.conn.Write(data)
}

func (w *protocolWriter) message(state ws.State, op ws.OpCode, data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return wsutil.WriteMessage(w.conn, state, op, data)
}

func forwardProtocol(source io.Reader, replies, destination *protocolWriter, state ws.State, normalize bool) error {
	const maxMessage = 64 << 20
	destinationState := ws.StateClientSide
	if state == ws.StateClientSide {
		destinationState = ws.StateServerSide
	}
	control := wsutil.ControlFrameHandler(replies, state)
	reader := wsutil.Reader{Source: source, State: state, MaxFrameSize: maxMessage, CheckUTF8: true, OnIntermediate: control}
	for {
		header, err := reader.NextFrame()
		if err != nil {
			return err
		}
		if header.OpCode.IsControl() {
			if err := control(header, &reader); err != nil {
				return err
			}
			continue
		}
		if header.OpCode != ws.OpText {
			return errors.New("non-text CDP message")
		}
		data, err := io.ReadAll(io.LimitReader(&reader, maxMessage+1))
		if err != nil {
			return err
		}
		if len(data) > maxMessage {
			return ErrLimit
		}
		if normalize {
			data, err = normalizeObscuraEvent(data)
			if err != nil {
				return err
			}
		}
		if err = destination.message(destinationState, ws.OpText, data); err != nil {
			return err
		}
	}
}
