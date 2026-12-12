package remotegit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/remotegit/pktline"
)

type wireReader struct {
	op  *operation
	src io.Reader
}

func (r wireReader) Read(p []byte) (int, error) {
	if err := r.op.ctx.Err(); err != nil {
		return 0, err
	}
	left := r.op.limits.MaxWireBytes - r.op.cost.WireBytes
	if left < 0 {
		return 0, &LimitError{Resource: "wire"}
	}
	if int64(len(p)) > left+1 {
		p = p[:left+1]
	}
	n, err := r.src.Read(p)
	r.op.cost.WireBytes += int64(n)
	if int64(n) > left {
		return n, &LimitError{Resource: "wire"}
	}
	return n, err
}
func safeSSHWord(s string) bool {
	if s == "" || s[0] == '-' {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}
func safeSSHPath(s string) bool {
	if s == "" || s == "/" {
		return false
	}
	for _, part := range strings.Split(strings.TrimPrefix(s, "/"), "/") {
		if !safeSSHWord(part) || part == "." || part == ".." {
			return false
		}
	}
	return true
}

type session struct {
	client   *Client
	op       *operation
	caps     map[string]string
	input    io.WriteCloser
	output   io.ReadCloser
	process  *exec.Cmd
	pr       *pktline.Reader
	waitOnce sync.Once
	waitErr  error
}

func (c *Client) session(op *operation) (*session, error) {
	s := &session{client: c, op: op, caps: map[string]string{}}
	var reader io.Reader
	if c.cfg.Transport == HTTPS {
		body, err := c.httpRequest(op, http.MethodGet, "/info/refs?service=git-upload-pack", nil)
		if err != nil {
			return nil, err
		}
		defer body.Close()
		// Advertisement limit is independent of the overall invocation wire budget.
		data, err := netpolicy.ReadBody(wireReader{op, body}, 1<<20)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	} else {
		command, err := c.uploadPack(op.ctx)
		if err != nil {
			return nil, err
		}
		s.process = command
		command.Stderr = io.Discard
		s.input, err = command.StdinPipe()
		if err != nil {
			return nil, err
		}
		s.output, err = command.StdoutPipe()
		if err != nil {
			s.input.Close()
			return nil, err
		}
		if err = command.Start(); err != nil {
			s.input.Close()
			s.output.Close()
			return nil, err
		}
		reader = wireReader{op, s.output}
	}
	s.pr = pktline.NewReader(reader)
	if err := s.readCapabilities(); err != nil {
		s.close()
		if ctxErr := op.ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if c.cfg.Transport != HTTPS {
			return nil, fmt.Errorf("%s upload-pack failed (check v2 support, executable, existing credentials and host trust): %w", c.cfg.Transport, err)
		}
		return nil, err
	}
	if c.cfg.Transport == HTTPS {
		if _, _, err := s.pr.ReadPkt(); err != io.EOF {
			s.close()
			if err != nil {
				return nil, err
			}
			return nil, ErrProtocol
		}
	}
	return s, nil
}
func (c *Client) uploadPack(ctx context.Context) (*exec.Cmd, error) {
	env := []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_PROTOCOL=version=2", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_COUNT=0", "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1", "GIT_ATTR_NOSYSTEM=1"}
	if c.cfg.Transport == Local {
		root, err := os.OpenRoot(c.endpoint.Path)
		if err != nil {
			return nil, err
		}
		objects, e1 := root.Lstat("objects")
		head, e2 := root.Lstat("HEAD")
		for _, name := range []string{"objects/info/alternates", "objects/info/http-alternates"} {
			if _, e := root.Lstat(name); e == nil || !errors.Is(e, os.ErrNotExist) {
				root.Close()
				return nil, errors.New("local fixtures may not use alternate object databases")
			}
		}
		root.Close()
		if e1 != nil || e2 != nil || !objects.IsDir() || objects.Mode()&os.ModeSymlink != 0 || !head.Mode().IsRegular() {
			return nil, errors.New("local transport requires a bare Git fixture")
		}
		// packObjectsHook is protected config: with system/global/environment config
		// removed, repository content cannot enable it. An empty override would be
		// interpreted as an actual hook command by Git, not as disabling the hook.
		cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath="+os.DevNull, "-c", "core.fsmonitor=false", "-c", "uploadpack.allowFilter=true", "-c", "uploadpack.allowAnySHA1InWant=true", "upload-pack", "--strict", c.endpoint.Path)
		cmd.Env = env
		cmd.WaitDelay = 2e9
		return cmd, nil
	}
	port := c.endpoint.Port()
	if port == "" {
		port = "22"
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return nil, ErrUnsafePath
	}
	// Resolve and validate the actual destination through the shared dial policy,
	// then pin SSH's second connection to that exact IP (no DNS rebinding window).
	conn, err := netpolicy.DialContext(ctx, "tcp", net.JoinHostPort(c.endpoint.Hostname(), port), c.cfg.Policy)
	if err != nil {
		return nil, err
	}
	host, _, err := net.SplitHostPort(conn.RemoteAddr().String())
	conn.Close()
	if err != nil {
		return nil, err
	}
	args := []string{"-F", os.DevNull, "-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oUpdateHostKeys=no", "-oAddKeysToAgent=no", "-oCheckHostIP=no", "-oForwardAgent=no", "-oControlMaster=no", "-oControlPath=none", "-oPermitLocalCommand=no", "-oClearAllForwardings=yes", "-oProxyCommand=none", "-oProxyJump=none", "-oRemoteCommand=none", "-oSendEnv=GIT_PROTOCOL", "-oHostKeyAlias=" + c.endpoint.Hostname(), "-oHostname=" + host, "-p", port}
	if c.endpoint.User != nil {
		args = append(args, "-l", c.endpoint.User.Username())
	}
	args = append(args, "--", c.endpoint.Hostname(), "git-upload-pack '"+c.endpoint.Path+"'")
	cmd := exec.CommandContext(ctx, "ssh", args...)
	// SSH uses existing default identity/known_hosts files, never writes or accepts
	// new keys. No user SSH config, agent forwarding, proxy commands or fallback.
	env = append(env, "HOME="+os.Getenv("HOME"))
	if agent := os.Getenv("SSH_AUTH_SOCK"); agent != "" {
		env = append(env, "SSH_AUTH_SOCK="+agent)
	}
	cmd.Env = env
	cmd.WaitDelay = 2e9
	return cmd, nil
}
func (c *Client) httpRequest(op *operation, method, suffix string, data []byte) (io.ReadCloser, error) {
	if int64(len(data)) > op.limits.MaxWireBytes-op.cost.WireBytes {
		return nil, &LimitError{Resource: "wire"}
	}
	op.cost.WireBytes += int64(len(data))
	req, err := http.NewRequestWithContext(op.ctx, method, c.canonical+suffix, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Git-Protocol", "version=2")
	req.Header.Set("User-Agent", "prowl-git/1")
	req.Header.Set("Accept-Encoding", "identity")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
		req.Header.Set("Accept", "application/x-git-upload-pack-result")
	}
	if c.cfg.Authorization != "" {
		req.Header.Set("Authorization", c.cfg.Authorization)
	}
	response, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	expected := "application/x-git-upload-pack-result"
	if method == http.MethodGet {
		expected = "application/x-git-upload-pack-advertisement"
	}
	if response.StatusCode != 200 || !strings.EqualFold(strings.TrimSpace(strings.Split(response.Header.Get("Content-Type"), ";")[0]), expected) {
		response.Body.Close()
		return nil, fmt.Errorf("Git HTTP response rejected (status %d, expected %s)", response.StatusCode, expected)
	}
	if encoding := response.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		response.Body.Close()
		return nil, &UnsupportedError{Feature: "HTTP-content-encoding", Value: encoding}
	}
	return response.Body, nil
}
func (s *session) readCapabilities() error {
	kind, p, err := s.pr.ReadPkt()
	if err != nil {
		return err
	}
	if kind == pktline.Data && string(p) == "# service=git-upload-pack\n" {
		kind, _, err = s.pr.ReadPkt()
		if err != nil || kind != pktline.Flush {
			return ErrProtocol
		}
		kind, p, err = s.pr.ReadPkt()
		if err != nil {
			return err
		}
	}
	if kind != pktline.Data || string(p) != "version 2\n" {
		return &UnsupportedError{Feature: "protocol", Value: "v2 required"}
	}
	total := 0
	for {
		kind, p, err = s.pr.ReadPkt()
		if err != nil {
			return err
		}
		if kind == pktline.Flush {
			break
		}
		if kind != pktline.Data {
			return ErrProtocol
		}
		total += len(p) + 4
		if total > 1<<20 {
			return &LimitError{Resource: "advertisement"}
		}
		key, value, _ := strings.Cut(strings.TrimSuffix(string(p), "\n"), "=")
		s.caps[key] = value
	}
	if format, ok := s.caps["object-format"]; ok && format != "sha1" {
		return &UnsupportedError{Feature: "object-format", Value: format}
	}
	if _, ok := s.caps["fetch"]; !ok {
		return &UnsupportedError{Feature: "fetch", Value: "not advertised"}
	}
	filter := false
	for _, capability := range strings.Fields(s.caps["fetch"]) {
		if capability == "filter" {
			filter = true
		}
	}
	if !filter {
		return &UnsupportedError{Feature: "filter", Value: "server cannot perform lazy filtered fetch"}
	}
	return nil
}
func (s *session) command(name string, args []string) error {
	var request bytes.Buffer
	writer := pktline.NewWriter(&request)
	if err := writer.Line("command=" + name); err != nil {
		return err
	}
	if _, ok := s.caps["object-format"]; ok {
		if err := writer.Line("object-format=sha1"); err != nil {
			return err
		}
	}
	if err := writer.Delim(); err != nil {
		return err
	}
	for _, arg := range args {
		if strings.ContainsAny(arg, "\r\n\x00") {
			return ErrUnsafePath
		}
		if err := writer.Line(arg); err != nil {
			return err
		}
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	if s.client.cfg.Transport == HTTPS {
		output, err := s.client.httpRequest(s.op, http.MethodPost, "/git-upload-pack", request.Bytes())
		if err != nil {
			return err
		}
		s.output = output
		s.pr = pktline.NewReader(wireReader{s.op, output})
		return nil
	}
	if int64(request.Len()) > s.op.limits.MaxWireBytes-s.op.cost.WireBytes {
		return &LimitError{Resource: "wire"}
	}
	s.op.cost.WireBytes += int64(request.Len())
	if _, err := s.input.Write(request.Bytes()); err != nil {
		return err
	}
	return s.input.Close() // one command per subprocess, so a successful EOF is verifiable
}
func (s *session) finish() error {
	kind, _, err := s.pr.ReadPkt()
	if err == nil && kind == pktline.ResponseEnd {
		_, _, err = s.pr.ReadPkt()
	}
	if err != io.EOF {
		if err != nil {
			return err
		}
		return ErrProtocol
	}
	if s.process != nil {
		s.waitOnce.Do(func() { s.waitErr = s.process.Wait() })
		if s.waitErr != nil {
			return fmt.Errorf("Git upload-pack failed: %w", s.waitErr)
		}
	}
	return s.op.ctx.Err()
}
func (s *session) close() {
	if s.input != nil {
		_ = s.input.Close()
	}
	if s.output != nil {
		_ = s.output.Close()
	}
	if s.process != nil {
		if s.process.Process != nil {
			_ = s.process.Process.Kill()
		}
		s.waitOnce.Do(func() { s.waitErr = s.process.Wait() })
	}
}
