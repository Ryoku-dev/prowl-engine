package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/spf13/cobra"
)

func newBatchCmd() *cobra.Command {
	var input string
	var responseBytes, responseTokens int
	var asJSON bool
	command := &cobra.Command{Use: "batch", Short: "Run 1 to 16 read-only context questions or ID lookups under one shared response budget", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		var reader io.Reader = cmd.InOrStdin()
		if input != "" {
			reader = bytes.NewBufferString(input)
		}
		data, err := io.ReadAll(io.LimitReader(reader, (1<<20)+1))
		if err != nil {
			return err
		}
		if len(data) > 1<<20 {
			return fmt.Errorf("batch input exceeds 1 MiB")
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		var requests []contextpacket.Request
		if err := decoder.Decode(&requests); err != nil {
			return fmt.Errorf("batch expects a JSON array of context requests: %w", err)
		}
		var trailing any
		if err := decoder.Decode(&trailing); err != io.EOF {
			return fmt.Errorf("batch has trailing JSON data")
		}
		for i := range requests {
			if requests[i].BudgetTokens == 0 && requests[i].BudgetBytes == 0 && requests[i].Mode != contextpacket.ModeFull {
				requests[i].BudgetTokens = 1800
			}
		}
		service, closeStore, err := openContextService(cmd.Context())
		if err != nil {
			return err
		}
		defer closeStore()
		packets, err := service.Batch(cmd.Context(), requests)
		if err != nil {
			return err
		}
		encode, err := contextValueEncoder(cmd, asJSON)
		if err != nil {
			return err
		}
		_, raw, err := contextpacket.EncodeBatch(packets, contextpacket.ResponseBudget{Bytes: responseBytes, Tokens: responseTokens}, encode)
		if err != nil {
			return err
		}
		_, err = cmd.OutOrStdout().Write(raw)
		return err
	}}
	command.Flags().StringVar(&input, "requests", "", "JSON array; otherwise read from stdin")
	command.Flags().IntVar(&responseBytes, "response-bytes", 16384, "complete shared response byte budget (0 disables)")
	command.Flags().IntVar(&responseTokens, "response-tokens", 0, "complete shared response estimated-token budget")
	command.Flags().BoolVar(&asJSON, "json", false, "emit the batch as JSON")
	return command
}
