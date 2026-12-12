// Package browser provides bounded, isolated, opt-in browser operations.
// Construction and discovery never launch a process. Each Run owns a fresh
// profile, process, page and guarded proxy, all discarded before it returns.
package browser

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/netpolicy"
)

type Backend string

const (
	Chromium Backend = "chromium"
	Obscura  Backend = "obscura"
)

var (
	ErrUnavailable  = errors.New("browser backend unavailable")
	ErrUnsupported  = errors.New("browser operation unsupported")
	ErrUnauthorized = errors.New("browser state-changing action not authorized")
	ErrClosed       = errors.New("browser service closed")
	ErrLimit        = errors.New("browser operation limit exceeded")
)

type CapabilityError struct {
	Backend           Backend
	Operation, Reason string
}

func (e *CapabilityError) Error() string {
	return fmt.Sprintf("%s browser %s: %s", e.Backend, e.Operation, e.Reason)
}
func (e *CapabilityError) Unwrap() error {
	if e.Operation == "launch" {
		return ErrUnavailable
	}
	return ErrUnsupported
}

type Limits struct {
	Timeout            time.Duration `json:"timeout"`
	ActionTimeout      time.Duration `json:"action_timeout"`
	MaxActions         int           `json:"max_actions"`
	MaxRequests        int           `json:"max_requests"`
	MaxNetworkBytes    int64         `json:"max_network_bytes"`
	MaxSnapshotBytes   int           `json:"max_snapshot_bytes"`
	MaxScreenshotBytes int           `json:"max_screenshot_bytes"`
	MaxAXNodes         int           `json:"max_ax_nodes"`
	MaxEvents          int           `json:"max_events"`
	Width              int           `json:"width"`
	Height             int           `json:"height"`
}

type Config struct {
	Backend Backend
	// Executable explicitly selects an existing binary. Obscura requires it;
	// Chromium can discover a system installation. No executable arguments,
	// remote endpoints, existing profiles, cookies or environment are accepted.
	Executable string
	Policy     netpolicy.Policy
	Limits     Limits
	TempDir    string
}

type Capability struct {
	Backend    Backend  `json:"backend"`
	Available  bool     `json:"available"`
	Validated  bool     `json:"validated"`
	Executable string   `json:"executable,omitempty"`
	Version    string   `json:"version,omitempty"` // Actual engine version, distinct from an impersonated CDP product.
	Product    string   `json:"product,omitempty"`
	Protocol   string   `json:"protocol,omitempty"`
	Revision   string   `json:"revision,omitempty"`
	Fidelity   string   `json:"fidelity"`
	Operations []string `json:"operations"`
	Reason     string   `json:"reason,omitempty"`
}

type ActionKind string

const (
	Click       ActionKind = "click"
	Fill        ActionKind = "fill"
	Press       ActionKind = "press"
	WaitVisible ActionKind = "wait_visible"
	WaitReady   ActionKind = "wait_ready"
	WaitHidden  ActionKind = "wait_hidden"
	WaitDelay   ActionKind = "wait_delay"
)

type Action struct {
	Kind     ActionKind    `json:"kind"`
	Selector string        `json:"selector,omitempty"` // CSS only, never JavaScript/XPath.
	Value    string        `json:"value,omitempty"`
	Key      string        `json:"key,omitempty"` // Enter, Tab, Escape, Space, Backspace, Delete, arrows, Home, End.
	Delay    time.Duration `json:"delay,omitempty"`
}

type Authorization struct {
	// The host must set this from the user's explicit intent, never page text.
	AllowStateChanges bool `json:"allow_state_changes"`
}

type Request struct {
	URL           string        `json:"url"`
	Actions       []Action      `json:"actions,omitempty"`
	Authorization Authorization `json:"authorization"`
	Screenshot    bool          `json:"screenshot,omitempty"`
	Accessibility bool          `json:"accessibility,omitempty"`
}

type AXNode struct {
	ID      string `json:"id"`
	Parent  string `json:"parent,omitempty"`
	Role    string `json:"role,omitempty"`
	Name    string `json:"name,omitempty"`
	Ignored bool   `json:"ignored,omitempty"`
}

type Event struct {
	Kind    string `json:"kind"`
	URL     string `json:"url,omitempty"`
	Message string `json:"message"`
	Status  int64  `json:"status,omitempty"`
}

type Snapshot struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	// RawHTML is the post-JavaScript DOM serialization, NOT HTTP wire bytes.
	RawHTML          string            `json:"raw_html"`
	Text             string            `json:"text"` // Normalized visible text, not Markdown or a factual assertion.
	RawSHA256        string            `json:"raw_sha256"`
	TextSHA256       string            `json:"text_sha256"`
	FetchedAt        time.Time         `json:"fetched_at"`
	Source           evidence.Source   `json:"source"`
	Coverage         evidence.Coverage `json:"coverage"`
	Accessibility    []AXNode          `json:"accessibility,omitempty"`
	PNG              []byte            `json:"png,omitempty"`
	Events           []Event           `json:"events,omitempty"`
	EventsDropped    int               `json:"events_dropped,omitempty"`
	Capability       Capability        `json:"capability"`
	CompletedActions int               `json:"completed_actions"`
	NetworkBytes     int64             `json:"network_bytes"`
	NetworkRequests  int               `json:"network_requests"`
}

type Service struct {
	config Config
	mu     sync.Mutex
	closed bool
	active map[uint64]context.CancelFunc
	next   uint64
	slot   chan struct{}
	wg     sync.WaitGroup
}

// New only validates configuration; it does not resolve URLs or start browsers.
func New(config Config) (*Service, error) {
	if config.Backend == "" {
		config.Backend = Chromium
	}
	if config.Backend != Chromium && config.Backend != Obscura {
		return nil, fmt.Errorf("unknown browser backend %q", config.Backend)
	}
	if config.Policy.Timeout < 0 || config.Policy.MaxRedirects < 0 {
		return nil, errors.New("negative browser network policy limit")
	}
	config.Policy.AllowedHosts = append([]string(nil), config.Policy.AllowedHosts...)
	if err := normalizeLimits(&config.Limits); err != nil {
		return nil, err
	}
	return &Service{config: config, active: make(map[uint64]context.CancelFunc), slot: make(chan struct{}, 1)}, nil
}

// Capabilities is discovery only. Operations are candidates until a Run reports
// Validated=true; optional methods are probed only when explicitly requested.
func (s *Service) Capabilities() Capability {
	c := Capability{Backend: s.config.Backend, Fidelity: "Chromium CDP; isolated headless viewport", Operations: []string{"read", "render", "snapshot", "accessibility", "screenshot", "click", "fill", "press", "wait"}}
	if c.Backend == Obscura {
		c.Fidelity = "Obscura native Rust/V8 engine; partial CDP, layout, accessibility and web APIs vary by binary; not Chromium pixel parity. Click uses semantic element activation, not pointer hit testing. Fill replaces the control value and dispatches input/change. Inline nodes may have zero layout geometry; wait_ready checks DOM presence, wait_visible still requires actual geometry. CDP product/revision may impersonate Chrome; Version is the executable build."
	}
	executable, err := resolveExecutable(s.config)
	if err != nil {
		c.Reason = err.Error()
		return c
	}
	c.Available, c.Executable = true, executable
	return c
}

func resolveExecutable(c Config) (string, error) {
	if c.Executable != "" {
		p, err := exec.LookPath(c.Executable)
		if err == nil {
			return p, nil
		}
		return "", &CapabilityError{c.Backend, "launch", "configured executable not found or not executable; select an existing installed binary"}
	}
	if c.Backend == Chromium {
		for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "chrome"} {
			if p, err := exec.LookPath(name); err == nil {
				return p, nil
			}
		}
	}
	return "", &CapabilityError{c.Backend, "launch", "set Executable to an existing system browser; no browser is installed or downloaded automatically"}
}

func normalizeLimits(l *Limits) error {
	if l.Timeout < 0 || l.ActionTimeout < 0 || l.MaxActions < 0 || l.MaxRequests < 0 || l.MaxNetworkBytes < 0 || l.MaxSnapshotBytes < 0 || l.MaxScreenshotBytes < 0 || l.MaxAXNodes < 0 || l.MaxEvents < 0 || l.Width < 0 || l.Height < 0 {
		return errors.New("negative browser limit")
	}
	if l.Timeout == 0 {
		l.Timeout = 45 * time.Second
	}
	if l.Timeout > 5*time.Minute {
		return fmt.Errorf("%w: timeout exceeds five minutes", ErrLimit)
	}
	if l.ActionTimeout == 0 {
		l.ActionTimeout = 10 * time.Second
	}
	if l.ActionTimeout > l.Timeout {
		l.ActionTimeout = l.Timeout
	}
	if l.MaxActions == 0 {
		l.MaxActions = 32
	}
	if l.MaxActions > 256 {
		return fmt.Errorf("%w: too many actions", ErrLimit)
	}
	if l.MaxRequests == 0 {
		l.MaxRequests = 256
	}
	if l.MaxRequests > 4096 {
		return fmt.Errorf("%w: too many network requests", ErrLimit)
	}
	if l.MaxNetworkBytes == 0 {
		l.MaxNetworkBytes = 32 << 20
	}
	if l.MaxNetworkBytes > 512<<20 {
		return fmt.Errorf("%w: network byte ceiling", ErrLimit)
	}
	if l.MaxSnapshotBytes == 0 {
		l.MaxSnapshotBytes = 2 << 20
	}
	if l.MaxSnapshotBytes > 16<<20 {
		return fmt.Errorf("%w: snapshot ceiling", ErrLimit)
	}
	if l.MaxScreenshotBytes == 0 {
		l.MaxScreenshotBytes = 4 << 20
	}
	if l.MaxScreenshotBytes > 32<<20 {
		return fmt.Errorf("%w: screenshot ceiling", ErrLimit)
	}
	if l.MaxAXNodes == 0 {
		l.MaxAXNodes = 2048
	}
	if l.MaxAXNodes > 8192 {
		return fmt.Errorf("%w: accessibility ceiling", ErrLimit)
	}
	if l.MaxEvents == 0 {
		l.MaxEvents = 128
	}
	if l.MaxEvents > 1024 {
		return fmt.Errorf("%w: event ceiling", ErrLimit)
	}
	if l.Width == 0 {
		l.Width = 1280
	}
	if l.Height == 0 {
		l.Height = 720
	}
	if l.Width > 4096 || l.Height > 4096 {
		return fmt.Errorf("%w: viewport ceiling", ErrLimit)
	}
	return nil
}

func validateRequest(r Request, l Limits) error {
	if len(r.URL) > 8192 || strings.TrimSpace(r.URL) == "" {
		return errors.New("browser requires a bounded HTTP(S) URL")
	}
	if len(r.Actions) > l.MaxActions {
		return fmt.Errorf("%w: actions", ErrLimit)
	}
	for i, a := range r.Actions {
		changing := a.Kind == Click || a.Kind == Fill || a.Kind == Press
		if changing && !r.Authorization.AllowStateChanges {
			return fmt.Errorf("action %d: %w", i, ErrUnauthorized)
		}
		if len(a.Selector) > 2048 || len(a.Value) > 16384 || strings.IndexByte(a.Selector, 0) >= 0 {
			return fmt.Errorf("action %d: %w: selector/value", i, ErrLimit)
		}
		if a.Delay < 0 || a.Delay > l.ActionTimeout {
			return fmt.Errorf("action %d: invalid delay", i)
		}
		switch a.Kind {
		case Click, Fill, Press, WaitVisible, WaitReady, WaitHidden:
			if strings.TrimSpace(a.Selector) == "" {
				return fmt.Errorf("action %d requires a CSS selector", i)
			}
		case WaitDelay:
			if a.Delay <= 0 {
				return fmt.Errorf("action %d requires a positive delay", i)
			}
		default:
			return fmt.Errorf("action %d: %w: %q", i, ErrUnsupported, a.Kind)
		}
		if a.Kind != WaitDelay && a.Delay != 0 || a.Kind == WaitDelay && a.Selector != "" || a.Kind != Fill && a.Value != "" || a.Kind != Press && a.Key != "" {
			return fmt.Errorf("action %d has fields not used by its kind", i)
		}
		if a.Kind == Press {
			if _, ok := keyValue(a.Key); !ok {
				return fmt.Errorf("action %d: %w: key %q", i, ErrUnsupported, a.Key)
			}
		}
	}
	return nil
}

// Close cancels and joins all running operations. Queued callers are rejected.
// New creates no resources, so closing an unused service has no side effects.
func (s *Service) Close() error {
	s.mu.Lock()
	s.closed = true
	for _, cancel := range s.active {
		cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}
