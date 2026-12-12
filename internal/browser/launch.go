package browser

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
)

type browserProcess struct {
	ctx         context.Context
	close       func()
	controlPort int
	bridgePort  int
	version     string
}

func chromiumOptions(executable, profile, proxy string, l Limits) []chromedp.ExecAllocatorOption {
	opts := append([]chromedp.ExecAllocatorOption(nil), chromedp.DefaultExecAllocatorOptions[:]...)
	return append(opts,
		chromedp.ExecPath(executable), chromedp.UserDataDir(profile), chromedp.ProxyServer(proxy),
		chromedp.WindowSize(l.Width, l.Height), chromedp.WSURLReadTimeout(min(l.Timeout, 15*time.Second)),
		chromedp.Flag("remote-debugging-address", "127.0.0.1"),
		chromedp.Flag("remote-debugging-port", "0"),
		chromedp.Flag("proxy-bypass-list", "<-loopback>"),
		// Chromium applies resolver rules even to the proxy's literal IP.
		// Exempt only that endpoint; destination DNS still belongs to the
		// guarded actual-dial policy, with no direct-network fallback.
		chromedp.Flag("host-resolver-rules", chromiumResolverRules(proxy)),
		chromedp.Flag("js-flags", "--max-old-space-size=256"),
		chromedp.Flag("disable-quic", true),
		chromedp.Flag("force-webrtc-ip-handling-policy", "disable_non_proxied_udp"),
		chromedp.Flag("webrtc-ip-handling-policy", "disable_non_proxied_udp"),
		chromedp.Flag("disable-features", "WebRtcHideLocalIpsWithMdns,WebTransport,WebUSB,WebBluetooth,DirectSockets,MediaRouter,OptimizationHints,AutofillServerCommunication,CertificateTransparencyComponentUpdater"),
		chromedp.Flag("disable-background-networking", true),
		chromedp.Flag("disable-component-update", true),
		chromedp.Flag("disable-sync", true),
		chromedp.Flag("disable-extensions", true),
		chromedp.Flag("disable-default-apps", true),
		chromedp.Flag("disable-domain-reliability", true),
		chromedp.Flag("disable-breakpad", true),
		chromedp.Flag("disable-client-side-phishing-detection", true),
		chromedp.Flag("disable-popup-blocking", false),
		chromedp.Flag("no-pings", true),
		// Never let chromedp silently disable Chromium's sandbox for root.
		chromedp.Flag("no-sandbox", false),
		chromedp.Env("HOME="+profile, "XDG_CONFIG_HOME="+profile, "XDG_CACHE_HOME="+profile,
			"HTTP_PROXY=", "HTTPS_PROXY=", "ALL_PROXY=", "NO_PROXY=", "http_proxy=", "https_proxy=", "all_proxy=", "no_proxy="),
	)
}

func chromiumResolverRules(proxy string) string {
	u, _ := url.Parse(proxy) // The proxy URL is constructed by startProxy.
	return "MAP * ~NOTFOUND, EXCLUDE " + u.Hostname()
}

func launchBrowser(ctx context.Context, c Config, executable, profile, proxy string) (browserProcess, error) {
	if c.Backend == Obscura {
		return launchObscura(ctx, c, executable, profile, proxy)
	}
	allocator, cancelAllocator := chromedp.NewExecAllocator(ctx, chromiumOptions(executable, profile, proxy, c.Limits)...)
	tab, cancelTab := chromedp.NewContext(allocator)
	cleanup := func() { cancelTab(); cancelAllocator() }
	if err := chromedp.Run(tab); err != nil {
		cleanup()
		return browserProcess{}, &CapabilityError{c.Backend, "launch", "could not start isolated Chromium CDP (check executable and OS sandbox): " + err.Error()}
	}
	port, err := chromiumControlPort(profile)
	if err != nil {
		cleanup()
		return browserProcess{}, &CapabilityError{c.Backend, "private CDP endpoint", err.Error()}
	}
	return browserProcess{ctx: tab, close: cleanup, controlPort: port}, nil
}

func obscuraArgs(profile, proxy string) []string {
	// These are the real single-worker serve flags, not Chromium flags.
	// No --identity, --allow-file-access or external CDP target is accepted.
	return []string{"--v8-flags", "--max-old-space-size=256", "serve", "--host", "127.0.0.1", "--port", "0", "--workers", "1", "--max-connections", "1", "--ready-file", filepath.Join(profile, "ready.json"), "--storage-dir", filepath.Join(profile, "storage"), "--proxy", proxy, "--quiet"}
}

func launchObscura(ctx context.Context, c Config, executable, profile, proxy string) (browserProcess, error) {
	command := exec.CommandContext(ctx, executable, obscuraArgs(profile, proxy)...)
	command.Dir = profile
	// Do not inherit identities, cookies, proxy bypass lists, CDP permissions,
	// helper executables, V8 flags or browser-specific environment settings.
	command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + profile, "XDG_CONFIG_HOME=" + profile, "XDG_CACHE_HOME=" + profile,
		"OBSCURA_ALLOW_PRIVATE_NETWORK=" + strconv.FormatBool(c.Policy.AllowPrivate),
		"OBSCURA_NAV_TIMEOUT_MS=" + strconv.FormatInt(c.Limits.Timeout.Milliseconds(), 10),
		"OBSCURA_CDP_COMMAND_TIMEOUT_MS=" + strconv.FormatInt(c.Limits.Timeout.Milliseconds()+1000, 10),
		"OBSCURA_FETCH_TIMEOUT_MS=" + strconv.FormatInt(c.Limits.ActionTimeout.Milliseconds(), 10),
		"OBSCURA_FETCH_MAX_BODY_BYTES=" + strconv.FormatInt(c.Limits.MaxNetworkBytes, 10),
		"OBSCURA_NETWORK_BODY_BUFFER_ENTRIES=0", "OBSCURA_MAX_LIVE_FRAMES=32"}
	command.Stdout, command.Stderr = io.Discard, io.Discard
	command.WaitDelay = 2 * time.Second
	version, err := obscuraVersion(ctx, executable, profile, command.Env)
	if err != nil {
		return browserProcess{}, &CapabilityError{Obscura, "launch", "cannot identify installed Obscura build: " + err.Error()}
	}
	if err := command.Start(); err != nil {
		return browserProcess{}, &CapabilityError{Obscura, "launch", err.Error()}
	}
	done := make(chan struct{})
	go func() { _ = command.Wait(); close(done) }()
	stop := func() { _ = command.Process.Kill(); <-done }
	endpoint, err := awaitObscura(ctx, filepath.Join(profile, "ready.json"), command.Process.Pid, done)
	if err != nil {
		stop()
		return browserProcess{}, &CapabilityError{Obscura, "launch", "serve requires --port 0 --ready-file and isolated proxy support: " + err.Error()}
	}
	// Normalize only the known optional-null wire incompatibility. Keep
	// interception enabled; losing a paused event would leave navigation hung.
	bridge, bridgePort, stopBridge, err := startObscuraBridge(ctx, endpoint)
	if err != nil {
		stop()
		return browserProcess{}, &CapabilityError{Obscura, "cdp", err.Error()}
	}
	allocator, cancelAllocator := chromedp.NewRemoteAllocator(ctx, bridge, chromedp.NoModifyURL)
	tab, cancelTab := chromedp.NewContext(allocator)
	cleanup := func() { cancelTab(); cancelAllocator(); stopBridge(); stop() }
	if err = chromedp.Run(tab); err != nil {
		cleanup()
		return browserProcess{}, &CapabilityError{Obscura, "cdp", "binary lacks chromedp's required Target/Runtime/Page protocol: " + err.Error()}
	}
	endpointURL, _ := url.Parse(endpoint)
	port, _ := strconv.Atoi(endpointURL.Port())
	return browserProcess{ctx: tab, close: cleanup, controlPort: port, bridgePort: bridgePort, version: version}, nil
}

func awaitObscura(ctx context.Context, path string, pid int, processDone <-chan struct{}) (string, error) {
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		endpoint, err := readObscuraReady(path, pid)
		if err == nil {
			return endpoint, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			return "", errors.New("private CDP readiness deadline exceeded")
		case <-processDone:
			return "", errors.New("Obscura exited before CDP readiness")
		case <-ticker.C:
		}
	}
}

func readObscuraReady(path string, pid int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return "", err
	}
	if len(data) > 4096 {
		return "", errors.New("oversized Obscura ready file")
	}
	var ready struct {
		PID           int    `json:"pid"`
		Host          string `json:"host"`
		Port          int    `json:"port"`
		WebsocketPath string `json:"websocket_path"`
	}
	if err = json.Unmarshal(data, &ready); err != nil {
		return "", err
	}
	if ready.PID != pid || ready.Host != "127.0.0.1" || ready.Port < 1 || ready.Port > 65535 || ready.WebsocketPath != "/devtools/browser" {
		return "", errors.New("Obscura did not publish its own private loopback CDP endpoint")
	}
	return (&url.URL{Scheme: "ws", Host: net.JoinHostPort(ready.Host, strconv.Itoa(ready.Port)), Path: ready.WebsocketPath}).String(), nil
}

func chromiumControlPort(profile string) (int, error) {
	f, err := os.Open(filepath.Join(profile, "DevToolsActivePort"))
	if err != nil {
		return 0, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return 0, err
	}
	if len(data) > 4096 {
		return 0, errors.New("oversized Chromium endpoint record")
	}
	line, _, _ := strings.Cut(string(data), "\n")
	port, err := strconv.Atoi(line)
	if err != nil || port < 1 || port > 65535 {
		return 0, errors.New("invalid private Chromium CDP port")
	}
	return port, nil
}

type boundedProcessOutput struct {
	strings.Builder
	limit int
}

func (b *boundedProcessOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, ErrLimit
	}
	return b.Builder.Write(p)
}

func obscuraVersion(ctx context.Context, executable, profile string, environment []string) (string, error) {
	versionCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	command := exec.CommandContext(versionCtx, executable, "--version")
	command.Dir, command.Env = profile, environment
	output := &boundedProcessOutput{limit: 1024}
	command.Stdout, command.Stderr, command.WaitDelay = output, io.Discard, time.Second
	if err := command.Run(); err != nil {
		return "", err
	}
	version := strings.TrimSpace(output.String())
	if !strings.HasPrefix(strings.ToLower(version), "obscura ") || strings.ContainsAny(version, "\r\n") {
		return "", errors.New("unexpected Obscura version response")
	}
	return version, nil
}
