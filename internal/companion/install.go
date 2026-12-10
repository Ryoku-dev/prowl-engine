package companion

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// ErrLicenseNotAccepted reports an install attempted without accepting the
// model's license.
var ErrLicenseNotAccepted = errors.New("model license not accepted")

// DefaultBaseURL is the only remote origin installs fetch from.
const DefaultBaseURL = "https://huggingface.co"

// InstallOptions controls an explicit, operator-initiated install.
type InstallOptions struct {
	// AcceptLicense must be true; the operator accepts Entry.License.
	AcceptLicense bool
	// From installs from a local directory holding the pinned files (an
	// offline mirror, a HuggingFace cache snapshot, a recovered copy). When set
	// the install performs no network access at all.
	From string
	// Force replaces an existing install.
	Force bool
	// BaseURL overrides DefaultBaseURL (tests, private mirrors serving the same
	// <repo>/resolve/<revision>/<file> layout). Bytes are still hash-pinned.
	BaseURL string
	// Client overrides the HTTP client. Its redirect policy is replaced so a
	// download can never be redirected off HTTPS.
	Client *http.Client
	// Progress, when set, receives byte counts per file as they are written.
	Progress func(file string, written, total int64)
}

// Manifest records an install. It is written last, so a directory without one
// is incomplete and never treated as installed.
type Manifest struct {
	Schema      int    `json:"schema"`
	Name        string `json:"name"`
	Repo        string `json:"repo"`
	Revision    string `json:"revision"`
	License     string `json:"license"`
	LicenseURL  string `json:"license_url"`
	Source      string `json:"source"`
	Files       []File `json:"files"`
	InstalledAt string `json:"installed_at"`
}

// InstallResult reports a completed install.
type InstallResult struct {
	Name     string `json:"name"`
	Dir      string `json:"dir"`
	Source   string `json:"source"`
	License  string `json:"license"`
	Bytes    int64  `json:"bytes"`
	Reused   bool   `json:"reused"`
	Identity string `json:"identity"`
}

// Install fetches a catalog model's pinned files (or copies them from
// opts.From), verifies every byte count and SHA-256, and moves the verified
// directory into ModelsHome. It refuses non-installable entries and any call
// without the license accepted. Nothing else in Prowl ever installs a model.
func Install(ctx context.Context, name string, opts InstallOptions) (InstallResult, error) {
	entry, ok := Lookup(name)
	if !ok {
		return InstallResult{}, fmt.Errorf("unknown companion model %q ('prowl models list')", name)
	}
	if !entry.Installable {
		if entry.Bundled {
			return InstallResult{}, fmt.Errorf("%s is compiled into the binary; nothing to install", entry.Name)
		}
		return InstallResult{}, fmt.Errorf("%s: %w (%s)", entry.Name, ErrNotLoadable, entry.Note)
	}
	if !opts.AcceptLicense {
		return InstallResult{}, fmt.Errorf("%s is licensed %s (%s): %w; rerun with --accept-license", entry.Name, entry.License, entry.LicenseURL, ErrLicenseNotAccepted)
	}
	home, err := ModelsHome()
	if err != nil {
		return InstallResult{}, err
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		return InstallResult{}, err
	}
	final := installDir(home, entry.Name)
	result := InstallResult{Name: entry.Name, Dir: final, License: entry.License, Bytes: entry.SizeBytes()}
	if _, err := os.Stat(filepath.Join(final, manifestFile)); err == nil && !opts.Force {
		// Open re-hashes the matrix and tokenizer against the pins, so a
		// corrupt or stale install is reported instead of silently reused.
		e, err := Open(ctx, entry.Name)
		if err != nil {
			return InstallResult{}, fmt.Errorf("%s is installed but does not load (%w); rerun with --force", entry.Name, err)
		}
		result.Reused, result.Source, result.Identity = true, SourceInstalled, e.EmbedModelID()
		return result, nil
	}

	tmp, err := os.MkdirTemp(home, ".install-"+entry.Name+"-")
	if err != nil {
		return InstallResult{}, err
	}
	committed := false
	defer func() {
		if !committed {
			os.RemoveAll(tmp)
		}
	}()

	var source string
	if opts.From != "" {
		from, err := expandPath(opts.From)
		if err != nil {
			return InstallResult{}, err
		}
		source = "local:" + from
		for _, f := range entry.Files {
			if err := copyPinned(ctx, from, tmp, f, opts.Progress); err != nil {
				return InstallResult{}, err
			}
		}
	} else {
		base := opts.BaseURL
		if base == "" {
			base = DefaultBaseURL
		}
		client := secureClient(opts.Client)
		source = fmt.Sprintf("%s/%s@%s", base, entry.Repo, entry.Revision)
		for _, f := range entry.Files {
			if err := downloadPinned(ctx, client, base, entry, tmp, f, opts.Progress); err != nil {
				return InstallResult{}, err
			}
		}
	}

	manifest := Manifest{
		Schema: 1, Name: entry.Name, Repo: entry.Repo, Revision: entry.Revision,
		License: entry.License, LicenseURL: entry.LicenseURL, Source: source,
		Files: entry.Files, InstalledAt: time.Now().UTC().Format(time.RFC3339),
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return InstallResult{}, err
	}
	if err := writeSynced(filepath.Join(tmp, manifestFile), data); err != nil {
		return InstallResult{}, err
	}
	if err := replaceDir(tmp, final); err != nil {
		return InstallResult{}, err
	}
	committed = true

	e, err := Open(ctx, entry.Name)
	if err != nil {
		return InstallResult{}, fmt.Errorf("%s installed but failed to load: %w", entry.Name, err)
	}
	result.Source, result.Identity = source, e.EmbedModelID()
	return result, nil
}

// secureClient copies base (or a default) and forbids any redirect that
// leaves HTTPS or exceeds ten hops. A plain-HTTP BaseURL (a test server) may
// redirect only within plain HTTP on the same host.
func secureClient(base *http.Client) *http.Client {
	c := &http.Client{}
	if base != nil {
		*c = *base
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		origin := via[0].URL
		if req.URL.Scheme == "https" {
			return nil
		}
		if origin.Scheme == "http" && req.URL.Scheme == "http" && req.URL.Host == origin.Host {
			return nil
		}
		return fmt.Errorf("refusing redirect to %s", req.URL.Redacted())
	}
	return c
}

func downloadPinned(ctx context.Context, client *http.Client, base string, entry Entry, dir string, f File, progress func(string, int64, int64)) error {
	u, err := url.JoinPath(base, entry.Repo, "resolve", entry.Revision, f.Name)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "prowl")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", f.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: http %d", f.Name, resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != f.Size {
		return fmt.Errorf("download %s: %w (server size %d, pinned %d)", f.Name, ErrHashMismatch, resp.ContentLength, f.Size)
	}
	return writePinned(ctx, resp.Body, dir, f, progress)
}

func copyPinned(ctx context.Context, from, dir string, f File, progress func(string, int64, int64)) error {
	rf, err := resolveFile(from, f.Name)
	if err != nil {
		return fmt.Errorf("install from %s: %w", from, err)
	}
	src, info, err := openResolved(rf.path)
	if err != nil {
		return err
	}
	defer src.Close()
	if info.Size() != f.Size {
		return fmt.Errorf("%s: %w (size %d, pinned %d)", rf.path, ErrHashMismatch, info.Size(), f.Size)
	}
	return writePinned(ctx, src, dir, f, progress)
}

// writePinned streams at most f.Size+1 bytes into dir/f.Name, hashing as it
// writes, and fails unless both the byte count and SHA-256 equal the pins.
func writePinned(ctx context.Context, r io.Reader, dir string, f File, progress func(string, int64, int64)) error {
	dst, err := os.OpenFile(filepath.Join(dir, f.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, copyErr := io.Copy(dst, &pinnedReader{ctx: ctx, r: io.LimitReader(r, f.Size+1), h: h, name: f.Name, total: f.Size, progress: progress})
	syncErr := dst.Sync()
	closeErr := dst.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		return fmt.Errorf("write %s: %w", f.Name, err)
	}
	if n != f.Size {
		return fmt.Errorf("%s: %w (got %d bytes, pinned %d)", f.Name, ErrHashMismatch, n, f.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != f.SHA256 {
		return fmt.Errorf("%s: %w (sha256 %s, pinned %s)", f.Name, ErrHashMismatch, got, f.SHA256)
	}
	return nil
}

type pinnedReader struct {
	ctx      context.Context
	r        io.Reader
	h        hash.Hash
	name     string
	total    int64
	written  int64
	progress func(string, int64, int64)
}

func (p *pinnedReader) Read(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.r.Read(b)
	if n > 0 {
		if p.h != nil {
			p.h.Write(b[:n])
		}
		p.written += int64(n)
		if p.progress != nil {
			p.progress(p.name, p.written, p.total)
		}
	}
	return n, err
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	return errors.Join(werr, f.Sync(), f.Close())
}

// replaceDir moves a verified tmp directory to final. An existing final is
// first renamed aside and removed only after the new one is in place.
func replaceDir(tmp, final string) error {
	var aside string
	if _, err := os.Lstat(final); err == nil {
		aside = fmt.Sprintf("%s.old-%s", final, randomSuffix())
		if err := os.Rename(final, aside); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, final); err != nil {
		if aside != "" {
			_ = os.Rename(aside, final)
		}
		return err
	}
	if aside != "" {
		return os.RemoveAll(aside)
	}
	return nil
}

func randomSuffix() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// FileCheck is the verification outcome of one installed file.
type FileCheck struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
}

// VerifyResult reports a full re-hash of an installed model.
type VerifyResult struct {
	Name     string      `json:"name"`
	Dir      string      `json:"dir"`
	Revision string      `json:"revision"`
	OK       bool        `json:"ok"`
	Files    []FileCheck `json:"files"`
}

// Verify re-hashes every pinned file of an installed model against the
// catalog and its manifest. It returns an error wrapping ErrHashMismatch when
// any file differs.
func Verify(ctx context.Context, name string) (VerifyResult, error) {
	entry, ok := Lookup(name)
	if !ok || !entry.Installable {
		return VerifyResult{}, fmt.Errorf("%q is not an installable companion model", name)
	}
	home, err := ModelsHome()
	if err != nil {
		return VerifyResult{}, err
	}
	dir := installDir(home, entry.Name)
	res := VerifyResult{Name: entry.Name, Dir: dir, Revision: entry.Revision, OK: true}
	manifest, err := readManifest(ctx, dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return res, fmt.Errorf("%s: %w", entry.Name, ErrNotInstalled)
		}
		return res, err
	}
	if manifest.Revision != entry.Revision {
		res.OK = false
		return res, fmt.Errorf("%s: %w (installed revision %s, catalog pins %s)", entry.Name, ErrHashMismatch, manifest.Revision, entry.Revision)
	}
	for _, f := range entry.Files {
		check := FileCheck{Name: f.Name}
		size, sum, err := hashFile(ctx, filepath.Join(dir, f.Name))
		check.Size, check.SHA256 = size, sum
		switch {
		case err != nil:
			check.Error = err.Error()
		case size != f.Size || sum != f.SHA256:
			check.Error = fmt.Sprintf("pinned %d bytes sha256 %s", f.Size, f.SHA256)
		default:
			check.OK = true
		}
		if !check.OK {
			res.OK = false
		}
		res.Files = append(res.Files, check)
	}
	if !res.OK {
		return res, fmt.Errorf("%s: %w", entry.Name, ErrHashMismatch)
	}
	return res, nil
}

func hashFile(ctx context.Context, path string) (int64, string, error) {
	f, info, err := openResolved(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	if info.Size() > maxMatrixBytes {
		return info.Size(), "", fmt.Errorf("%s exceeds %d bytes", path, maxMatrixBytes)
	}
	h := sha256.New()
	n, err := io.Copy(h, &pinnedReader{ctx: ctx, r: io.LimitReader(f, maxMatrixBytes+1)})
	if err != nil {
		return n, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func readManifest(ctx context.Context, dir string) (Manifest, error) {
	var m Manifest
	raw, _, err := readBounded(ctx, filepath.Join(dir, manifestFile), maxSmallJSONBytes)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("%s: %w", filepath.Join(dir, manifestFile), err)
	}
	return m, nil
}

// Remove deletes an installed catalog model.
func Remove(name string) (string, error) {
	entry, ok := Lookup(name)
	if !ok || !entry.Installable {
		return "", fmt.Errorf("%q is not an installable companion model", name)
	}
	home, err := ModelsHome()
	if err != nil {
		return "", err
	}
	dir := installDir(home, entry.Name)
	if _, err := os.Lstat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return dir, fmt.Errorf("%s: %w", entry.Name, ErrNotInstalled)
		}
		return dir, err
	}
	return dir, os.RemoveAll(dir)
}
