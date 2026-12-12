package remotegit

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/remotegit/object"
	"github.com/neur0map/prowl/internal/remotegit/pack"
	"github.com/neur0map/prowl/internal/remotegit/pktline"
)

type gitFixture struct {
	objects map[object.OID]pack.Raw
	head    object.OID
	parent  object.OID
	tree    object.OID
	paths   map[string]object.OID
}

func testEnvironment(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	for _, key := range []string{"HOME", "PROWL_BRAIN_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(key, filepath.Join(root, key))
	}
}
func newFixture(t *testing.T) *gitFixture {
	t.Helper()
	f := &gitFixture{objects: map[object.OID]pack.Raw{}, paths: map[string]object.OID{}}
	add := func(typ object.Type, data []byte) object.OID {
		oid := object.Hash(typ, data)
		f.objects[oid] = pack.Raw{OID: oid, Type: typ, Data: data}
		return oid
	}
	for p, body := range map[string]string{"a.txt": "needle one\nneedle two\n", "b.bin": "binary\x00needle\n", "lfs.txt": "version https://git-lfs.github.com/spec/v1\noid sha256:0123\nsize 42\n", "src/main.go": "package fixture\n// needle three\n", "escape": "/etc/passwd"} {
		f.paths[p] = add(object.Blob, []byte(body))
	}
	tree := func(entries []object.Entry) object.OID {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
		var b bytes.Buffer
		for _, entry := range entries {
			fmt.Fprintf(&b, "%o %s\x00", entry.Mode, entry.Name)
			b.Write(entry.OID[:])
		}
		return add(object.Tree, b.Bytes())
	}
	subtree := tree([]object.Entry{{Name: "main.go", Mode: object.ModeFile, OID: f.paths["src/main.go"]}})
	empty := tree(nil)
	f.parent = add(object.Commit, []byte("tree "+empty.String()+"\nauthor Fixture <fixture@example.invalid> 1700000000 +0000\ncommitter Fixture <fixture@example.invalid> 1700000000 +0000\n\nparent\n"))
	f.tree = tree([]object.Entry{{Name: "a.txt", Mode: object.ModeFile, OID: f.paths["a.txt"]}, {Name: "b.bin", Mode: object.ModeFile, OID: f.paths["b.bin"]}, {Name: "escape", Mode: object.ModeSymlink, OID: f.paths["escape"]}, {Name: "lfs.txt", Mode: object.ModeFile, OID: f.paths["lfs.txt"]}, {Name: "module", Mode: object.ModeGitlink, OID: f.parent}, {Name: "src", Mode: object.ModeDir, OID: subtree}})
	f.head = add(object.Commit, []byte("tree "+f.tree.String()+"\nparent "+f.parent.String()+"\nauthor Fixture <fixture@example.invalid> 1700000001 +0000\ncommitter Fixture <fixture@example.invalid> 1700000001 +0000\n\nfixture\n"))
	return f
}
func (f *gitFixture) bare(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "fixture.git")
	put := func(name string, data []byte) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("HEAD", []byte("ref: refs/heads/main\n"))
	put("refs/heads/main", []byte(f.head.String()+"\n"))
	put("config", []byte("[core]\n repositoryformatversion = 0\n bare = true\n"))
	for oid, raw := range f.objects {
		var b bytes.Buffer
		zw := zlib.NewWriter(&b)
		_, _ = zw.Write(object.Header(raw.Type, len(raw.Data)))
		_, _ = zw.Write(raw.Data)
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		name := oid.String()
		put(filepath.Join("objects", name[:2], name[2:]), b.Bytes())
	}
	return root
}
func testPack(t *testing.T, raws []pack.Raw) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("PACK")
	_ = binary.Write(&b, binary.BigEndian, uint32(2))
	_ = binary.Write(&b, binary.BigEndian, uint32(len(raws)))
	for _, raw := range raws {
		size := len(raw.Data)
		first := byte(raw.Type)<<4 | byte(size&15)
		size >>= 4
		if size > 0 {
			first |= 128
		}
		b.WriteByte(first)
		for size > 0 {
			v := byte(size & 127)
			size >>= 7
			if size > 0 {
				v |= 128
			}
			b.WriteByte(v)
		}
		zw := zlib.NewWriter(&b)
		if _, err := zw.Write(raw.Data); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	}
	sum := sha1.Sum(b.Bytes())
	b.Write(sum[:])
	return b.Bytes()
}

type protocolFixture struct {
	fixture      *gitFixture
	mu           sync.Mutex
	batches      []int
	blobWants    int
	corrupt      bool
	trailing     bool
	progress     int
	filter       bool
	rejectFilter bool
	format       string
	deny         bool
	server       *httptest.Server
}

func serveFixture(t *testing.T, f *gitFixture) *protocolFixture {
	t.Helper()
	p := &protocolFixture{fixture: f, filter: true, format: "sha1"}
	p.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		writer := pktline.NewWriter(w)
		if p.deny {
			w.WriteHeader(403)
			return
		}
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
			_ = writer.Line("version 2")
			_ = writer.Line("ls-refs=unborn")
			capability := "fetch=shallow"
			if p.filter {
				capability += " filter"
			}
			_ = writer.Line(capability)
			_ = writer.Line("object-format=" + p.format)
			_ = writer.Flush()
			return
		}
		w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
		data, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			t.Error(err)
			return
		}
		if bytes.Contains(data, []byte("command=ls-refs")) {
			_ = writer.Line(f.head.String() + " HEAD symref-target:refs/heads/main")
			_ = writer.Line(f.head.String() + " refs/heads/main")
			_ = writer.Flush()
			return
		}
		reader := pktline.NewReader(bytes.NewReader(data))
		var raws []pack.Raw
		var filter string
		for {
			kind, payload, err := reader.ReadPkt()
			if err != nil {
				t.Error(err)
				return
			}
			if kind == pktline.Flush {
				break
			}
			line := strings.TrimSuffix(string(payload), "\n")
			if value, ok := strings.CutPrefix(line, "filter "); ok {
				filter = value
			}
			if value, ok := strings.CutPrefix(line, "want "); ok {
				oid, err := object.ParseOID(value)
				if err != nil {
					t.Error(err)
					return
				}
				if raw, ok := f.objects[oid]; ok {
					raws = append(raws, raw)
					if raw.Type == object.Blob {
						p.blobWants++
					}
				}
			}
		}
		p.batches = append(p.batches, len(raws))
		wire := testPack(t, raws)
		if p.corrupt {
			wire[len(wire)-1] ^= 1
		}
		if p.rejectFilter || filter != "tree:0" {
			_ = writer.Line("ERR filter 'tree' not supported")
			_ = writer.Flush()
			return
		}
		_ = writer.Line("packfile")
		for range p.progress {
			_ = writer.Data(append([]byte{2}, bytes.Repeat([]byte{'p'}, 1024)...))
		}
		for len(wire) > 0 {
			n := len(wire)
			if n > 32000 {
				n = 32000
			}
			_ = writer.Data(append([]byte{1}, wire[:n]...))
			wire = wire[n:]
		}
		_ = writer.Flush()
		if p.trailing {
			_ = writer.Line("unexpected")
		}
	}))
	t.Cleanup(p.server.Close)
	return p
}
func (p *protocolFixture) client(t *testing.T, scope string, limits Limits) *Client {
	t.Helper()
	c, err := New(Config{URL: p.server.URL + "/fixture.git", Transport: HTTPS, AccessScope: scope, CacheDir: t.TempDir(), Policy: netpolicy.Policy{AllowPrivate: true}, Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	// Only test TLS trust is injected; production clients always use netpolicy.
	c.http.Transport = p.server.Client().Transport
	t.Cleanup(func() { _ = c.Close() })
	return c
}
