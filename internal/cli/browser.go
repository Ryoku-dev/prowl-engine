package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/browser"
	"github.com/spf13/cobra"
)

func newBrowserCmd() *cobra.Command {
	group := &cobra.Command{Use: "browser", Short: "Inspect an isolated browser page with explicit bounded actions"}
	nativeFlags(group)
	var backend, executable string
	group.PersistentFlags().StringVar(&backend, "backend", "chromium", "browser backend: chromium or obscura (never substituted)")
	group.PersistentFlags().StringVar(&executable, "executable", "", "existing browser executable (Obscura defaults to PROWL_OBSCURA)")
	group.AddCommand(&cobra.Command{Use: "capabilities", Short: "Discover installed backend candidates without starting a browser", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		result, err := application.Browse(nativeContext(cmd), ".", application.BrowserRequest{Operation: "capabilities", Backend: backend, Executable: executable})
		if err != nil {
			return err
		}
		return writeNative(cmd, result)
	}})
	var allowPrivate, allowChanges, accessibility, noRetain bool
	var screenshot, actions string
	var timeout int
	read := &cobra.Command{Use: "read URL", Short: "Read/render a fresh isolated page; optionally act, inspect accessibility, or export a PNG", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		parsed, err := browserActions(actions)
		if err != nil {
			return err
		}
		ctx := nativeContext(cmd)
		var screenshotPath string
		if screenshot != "" {
			screenshotPath, err = application.ResolvePath(ctx, screenshot)
			if err != nil {
				return err
			}
		}
		result, err := application.Browse(ctx, ".", application.BrowserRequest{Operation: "read", URL: args[0], Backend: backend, Executable: executable, AllowPrivate: allowPrivate, AllowStateChanges: allowChanges, Accessibility: accessibility, Screenshot: screenshotPath != "", NoRetain: noRetain, Actions: parsed, TimeoutMS: timeout})
		if err != nil {
			return err
		}
		if screenshotPath != "" {
			artifact, err := exportBrowserPNG(screenshotPath, result.PNG)
			if err != nil {
				return err
			}
			result.Screenshot = artifact
		}
		return writeNative(cmd, result)
	}}
	read.Flags().BoolVar(&allowPrivate, "allow-private", false, "allow explicit local/LAN destinations; metadata endpoints remain denied")
	read.Flags().BoolVar(&allowChanges, "allow-state-changes", false, "authorize typed click/fill/press and non-read requests")
	read.Flags().BoolVar(&accessibility, "accessibility", false, "include bounded accessibility tree from this backend")
	read.Flags().StringVar(&screenshot, "screenshot", "", "export viewport PNG to a new private file (outside managed retention)")
	read.Flags().BoolVar(&noRetain, "no-retain", false, "inspect without opening or writing research retention")
	read.Flags().StringVar(&actions, "actions", "", "bounded JSON array of typed actions; delay is in nanoseconds; no arbitrary JavaScript")
	read.Flags().IntVar(&timeout, "timeout-ms", 0, "total operation deadline in milliseconds (default 45000, maximum 300000)")
	group.AddCommand(read)
	return group
}

func browserActions(raw string) ([]browser.Action, error) {
	if raw == "" {
		return nil, nil
	}
	if len(raw) > 256<<10 {
		return nil, errors.New("browser actions exceed 256KiB")
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, errors.New("browser actions must be a JSON array")
	}
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	var actions []browser.Action
	if err := decoder.Decode(&actions); err != nil {
		return nil, errors.New("browser actions must be a JSON array of typed actions")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, errors.New("browser actions must contain exactly one JSON array")
	}
	if len(actions) > 32 {
		return nil, errors.New("browser actions exceed the 32-action limit")
	}
	return actions, nil
}

func exportBrowserPNG(path string, png []byte) (*application.BrowserArtifact, error) {
	if len(png) < 8 || string(png[:8]) != "\x89PNG\r\n\x1a\n" {
		return nil, errors.New("browser returned no PNG to export")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, fmt.Errorf("create private screenshot export: %w", err)
	}
	_, writeErr := file.Write(png)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(path) // Only the file this operation created.
		return nil, fmt.Errorf("write screenshot export: %w", err)
	}
	hash := sha256.Sum256(png)
	return &application.BrowserArtifact{Path: path, SHA256: hex.EncodeToString(hash[:]), Bytes: len(png), Exported: true}, nil
}
