package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/neur0map/prowl/internal/companion"
	"github.com/spf13/cobra"
)

func newModelsCmd() *cobra.Command {
	command := &cobra.Command{Use: "models", Short: "Inspect, explicitly install, and evaluate optional local static companion models"}
	list := &cobra.Command{Use: "list", Short: "List model sizes, exact licenses, and supported runtimes", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error { return writeAgentValue(cmd, companion.Catalog()) }}
	status := &cobra.Command{Use: "status", Short: "Show locally available catalog models without downloading anything", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := companion.ModelsHome()
		if err != nil {
			return err
		}
		type availability struct {
			Name      string `json:"name"`
			Bundled   bool   `json:"bundled"`
			Installed bool   `json:"installed"`
			Path      string `json:"path,omitempty"`
		}
		rows := make([]availability, 0)
		for _, entry := range companion.Catalog() {
			row := availability{Name: entry.Name, Bundled: entry.Bundled, Installed: entry.Bundled}
			if entry.Installable {
				row.Path = filepath.Join(home, entry.Name)
				info, err := os.Stat(filepath.Join(row.Path, "manifest.json"))
				row.Installed = err == nil && info.Mode().IsRegular()
			}
			rows = append(rows, row)
		}
		return writeAgentValue(cmd, rows)
	}}
	info := &cobra.Command{Use: "info [model-or-directory]", Short: "Load and report a local model's content identity and dimensions", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		spec := "bundled"
		if len(args) > 0 {
			spec = args[0]
		}
		model, err := companion.Open(cmd.Context(), spec)
		if err != nil {
			return err
		}
		return writeAgentValue(cmd, model.Info())
	}}
	var accept, force bool
	var from string
	install := &cobra.Command{Use: "install <catalog-name>", Short: "Explicitly install hash-pinned model files; never happens during a query", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		result, err := companion.Install(cmd.Context(), args[0], companion.InstallOptions{AcceptLicense: accept, Force: force, From: from})
		if err != nil {
			return err
		}
		return writeAgentValue(cmd, result)
	}}
	install.Flags().BoolVar(&accept, "accept-license", false, "accept the selected model's stated license")
	install.Flags().BoolVar(&force, "force", false, "replace an existing install")
	install.Flags().StringVar(&from, "from", "", "copy verified files from a local directory; do not use the network")
	verify := &cobra.Command{Use: "verify <catalog-name>", Short: "Re-hash every installed file against its catalog pins", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		result, err := companion.Verify(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		return writeAgentValue(cmd, result)
	}}
	remove := &cobra.Command{Use: "remove <catalog-name>", Short: "Remove an optional model installed by Prowl; bundled weights cannot be removed", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		path, err := companion.Remove(args[0])
		if err != nil {
			return err
		}
		return writeAgentValue(cmd, map[string]string{"removed": path})
	}}
	var specs []string
	var corpusPath string
	evaluate := &cobra.Command{Use: "evaluate", Short: "Measure code, prose, and memory recall on a small labeled corpus; never changes defaults", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		corpus := companion.BuiltinCorpus()
		if corpusPath != "" {
			file, err := os.Open(corpusPath)
			if err != nil {
				return err
			}
			defer file.Close()
			corpus, err = companion.LoadCorpus(file)
			if err != nil {
				return err
			}
		}
		report, err := companion.Evaluate(cmd.Context(), specs, corpus)
		if err != nil {
			return err
		}
		return writeAgentValue(cmd, report)
	}}
	evaluate.Flags().StringSliceVar(&specs, "models", []string{"bundled"}, "installed names or local directories, comma separated")
	evaluate.Flags().StringVar(&corpusPath, "corpus", "", "local labeled JSON corpus (default: small built-in experiment)")
	command.AddCommand(list, status, info, install, verify, remove, evaluate, newModelsCacheCmd())
	command.Long = fmt.Sprintf("Local model management. Bundled Potion code embeddings remain the default. Optional static models run in Go without a daemon or gateway. Downloads happen only with models install --accept-license. Default remote source: %s", companion.DefaultBaseURL)
	return command
}
