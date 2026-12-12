package remotegit

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/neur0map/prowl/internal/remotegit/object"
)

type treeFrame struct {
	Tree  string `json:"t"`
	Path  string `json:"p"`
	Index int    `json:"i"`
}
type continuation struct {
	Binding  string      `json:"b"`
	Started  bool        `json:"s,omitempty"`
	Frames   []treeFrame `json:"f,omitempty"`
	Index    int         `json:"i,omitempty"`
	Current  string      `json:"c,omitempty"`
	Pending  []string    `json:"p,omitempty"`
	Line     int         `json:"l,omitempty"`
	Frontier []string    `json:"q,omitempty"`
	Seen     []string    `json:"v,omitempty"`
}

func fingerprint(value any) string {
	data, _ := json.Marshal(value)
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}
func (c *Client) binding(op, snapshot, query string) string {
	return fingerprint([]string{c.scope, op, snapshot, query})
}
func (c *Client) encode(state continuation, op, snapshot, query string) string {
	state.Binding = c.binding(op, snapshot, query)
	data, _ := json.Marshal(state)
	if len(data) > 6144 {
		return ""
	}
	mac := hmac.New(sha256.New, c.tokenKey[:])
	mac.Write(data)
	return base64.RawURLEncoding.EncodeToString(data) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (c *Client) decode(token, op, snapshot, query string) (continuation, error) {
	if token == "" {
		return continuation{}, nil
	}
	if len(token) > 8300 {
		return continuation{}, ErrContinuation
	}
	body, signature, ok := strings.Cut(token, ".")
	if !ok {
		return continuation{}, ErrContinuation
	}
	data, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return continuation{}, ErrContinuation
	}
	sig, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return continuation{}, ErrContinuation
	}
	mac := hmac.New(sha256.New, c.tokenKey[:])
	mac.Write(data)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return continuation{}, ErrContinuation
	}
	var state continuation
	if err = json.Unmarshal(data, &state); err != nil || state.Binding != c.binding(op, snapshot, query) {
		return continuation{}, ErrContinuation
	}
	if state.Index < 0 || state.Line < 0 || len(state.Pending) > 8 || len(state.Frames) > c.cfg.Limits.MaxDepth || len(state.Seen) > c.cfg.Limits.MaxObjects {
		return continuation{}, ErrContinuation
	}
	return state, nil
}
func (r *Repository) cursorPin() string { return r.snapshot.Commit + ":" + r.snapshot.RootTree }
func (r *Repository) nextToken(result *Result, op *operation, state continuation, name, query string) {
	token := r.client.encode(state, name, r.cursorPin(), query)
	if token == "" || op.admit(int64(len(token))) != nil {
		partial(result, "continuation-limit")
		return
	}
	result.Coverage.Next = token
}

type walker struct {
	repo      *Repository
	op        *operation
	state     continuation
	recursive bool
}

func (r *Repository) walker(op *operation, p string, recursive bool, state continuation) (*walker, error) {
	w := &walker{repo: r, op: op, state: state, recursive: recursive}
	if state.Started {
		return w, nil
	}
	e, err := r.lookup(op, p)
	if err != nil {
		return nil, err
	}
	w.state.Started = true
	if e.IsDir() {
		w.state.Frames = []treeFrame{{Tree: e.OID.String(), Path: p}}
	} else {
		w.state.Current = p
	}
	return w, nil
}
func (w *walker) next() (Entry, bool, error) {
	if err := w.op.ctx.Err(); err != nil {
		return Entry{}, false, err
	}
	if w.state.Current != "" {
		if w.op.files >= w.op.limits.MaxFiles {
			return Entry{}, false, &LimitError{Resource: "files"}
		}
		p := w.state.Current
		e, err := w.repo.lookup(w.op, p)
		if err != nil {
			return Entry{}, false, err
		}
		w.state.Current = ""
		w.op.files++
		return w.repo.entry(p, e), true, nil
	}
	if len(w.state.Pending) > 0 {
		if w.op.files >= w.op.limits.MaxFiles {
			return Entry{}, false, &LimitError{Resource: "files"}
		}
		p := w.state.Pending[0]
		e, err := w.repo.lookup(w.op, p)
		if err != nil {
			return Entry{}, false, err
		}
		w.state.Pending = w.state.Pending[1:]
		w.op.files++
		return w.repo.entry(p, e), true, nil
	}
	for len(w.state.Frames) > 0 {
		index := len(w.state.Frames) - 1
		frame := &w.state.Frames[index]
		oid, err := object.ParseOID(frame.Tree)
		if err != nil {
			return Entry{}, false, ErrContinuation
		}
		entries, err := w.repo.entries(w.op, oid)
		if err != nil {
			return Entry{}, false, err
		}
		if frame.Index < 0 || frame.Index > len(entries) {
			return Entry{}, false, ErrContinuation
		}
		if frame.Index == len(entries) {
			w.state.Frames = w.state.Frames[:index]
			continue
		}
		if w.op.files >= w.op.limits.MaxFiles {
			return Entry{}, false, &LimitError{Resource: "files"}
		}
		e := entries[frame.Index]
		p := e.Name
		if frame.Path != "" {
			p = frame.Path + "/" + p
		}
		if err := safePath(p, false); err != nil {
			return Entry{}, false, err
		}
		if e.IsDir() && w.recursive && len(w.state.Frames) >= w.op.limits.MaxDepth {
			return Entry{}, false, &LimitError{Resource: "depth"}
		}
		frame.Index++
		w.op.files++
		if e.IsDir() && w.recursive {
			w.state.Frames = append(w.state.Frames, treeFrame{Tree: e.OID.String(), Path: p})
		}
		return w.repo.entry(p, e), true, nil
	}
	return Entry{}, false, nil
}
func (w *walker) retry(entry Entry) {
	// The tree cursor already advanced. Replaying this exact member before its
	// remaining child frontier is safe, including a directory entry on List.
	w.state.Current = entry.Path
}
func isLimit(err error) bool { return errors.Is(err, ErrLimit) }
