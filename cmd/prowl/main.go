package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/neur0map/prowl/internal/cli"
	versionpkg "github.com/neur0map/prowl/internal/version"
)

var version = "v0.19.2" // stamped; also fed to internal/version

// commit is the full 40-hex source commit, stamped in release builds
// (-ldflags "-X main.commit=<sha>"). It is empty for a local or downloaded
// build, which reads honestly as an unknown-origin install.
var commit = ""

// managedBy is stamped at build time for packaged binaries
// (-ldflags "-X main.managedBy=pacman"). When set, `prowl update` defers to
// the package manager instead of self-updating. It is empty for a self-built
// or downloaded binary.
var managedBy = ""

func main() {
	root := newRootCommand(version, commit, managedBy)
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// newRootCommand assembles the root command and stamps the build identity the
// version and update commands read. version and commit are injected so the
// composition is testable without rebuilding the binary. Run without a
// subcommand, the root prints its help.
func newRootCommand(version, commit, managedBy string) *cobra.Command {
	root := &cobra.Command{
		Use:   "prowl",
		Short: "Local code intelligence for coding agents and editors",
		Long: `Prowl indexes a repository locally and answers structural and semantic
questions about it from a cited index, over the CLI, MCP, and LSP.

Agent quickstart (TOON output is token-lean; add --json for machine parsing):
  prowl agent boot                                zero-init capabilities and scoped memory; no indexing
  prowl brain status                              inspect automatic memory and privacy controls
  prowl git status                                inspect repository-wide Git state without indexing
  prowl git preflight --help                       check exact commit/publication candidates; no writes
  prowl context search "<question>"                retrieve code and knowledge within a wire budget
  prowl batch --requests '<json>'                  share one budget across related read-only queries
  prowl brain recall "<question>"                  recover scoped observations and durable notes
  prowl traverse <path>                            follow typed, bounded static relationships
  prowl orient                                    find structural communities and entry files
  prowl overview                                  map the repo (languages, subsystems, entrypoints)
  prowl find <name>                               locate a symbol, then 'def <id>' reads just it
  prowl search <text>                             semantic + full-text content search
  prowl peek <file:start-end>                     read a bounded, cited line range of any hit
  prowl impact <path>                             what breaks if you change a file
  prowl capabilities search "<intent>"            find the right command by intent
  prowl review plan                               capture and partition the current change

Recognized projects work immediately; code queries lazily build their managed index.
Unknown folders require 'prowl brain projects attach PATH'. Optional reviewed setup:
  prowl init                                      configure integrations and reviewed project knowledge

Every command accepts --format {toon,json,human,markdown} and --json.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       version,
	}
	root.CompletionOptions.HiddenDefaultCmd = true
	// --version reports the semantic version and, for a release build, the
	// source commit it was stamped with. A local build has no commit, so the
	// suffix is dropped and only the version prints.
	versionTemplate := "prowl version {{.Version}}\n"
	if commit != "" {
		versionTemplate = "prowl version {{.Version}} (commit " + commit + ")\n"
	}
	root.SetVersionTemplate(versionTemplate)
	// The version and update commands read the build identity from
	// internal/version. Stamp both fields once, before any command is
	// registered, so they report the version and commit the binary actually
	// is. An empty commit reads as an unknown-origin install.
	versionpkg.Version = version
	versionpkg.Commit = commit
	cli.Register(root, version, managedBy)
	return root
}
