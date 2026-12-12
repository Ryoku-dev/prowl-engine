package cli

import (
	"github.com/neur0map/prowl/internal/application"
	"github.com/spf13/cobra"
)

func newModelsCacheCmd() *cobra.Command {
	command := &cobra.Command{Use: "cache", Short: "Inspect or clear this owner/session's derived model cache", Long: "RAM status and clear cover this process only, not another running MCP/embedded process. One-shot CLI RAM ends at exit. Optional encrypted vector disk storage requires PROWL_MODEL_CACHE_DIR and PROWL_MODEL_CACHE_KEY_FILE (an owner-only file containing exactly 32 raw key bytes). No key is generated or saved. Tokens remain RAM-only. Installed immutable model weights are not deleted."}
	for _, operation := range []string{"status", "clear"} {
		operation := operation
		child := &cobra.Command{Use: operation, Args: cobra.NoArgs, Short: operation + " the current owner/session model cache", RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := application.ManageModelCache(nativeContext(cmd), "", operation == "clear")
			if err != nil {
				return err
			}
			return writeNative(cmd, result)
		}}
		nativeFlags(child)
		command.AddCommand(child)
	}
	return command
}
