package cli

import (
	"fmt"
	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/spf13/cobra"
)

type bootMemory struct {
	ID        string              `json:"id"`
	Ref       string              `json:"ref"`
	Summary   string              `json:"summary"`
	Trust     string              `json:"trust"`
	Freshness string              `json:"freshness"`
	Evidence  []learning.Evidence `json:"evidence,omitempty"`
	Origin    brain.Origin        `json:"origin"`
}
type agentBoot struct {
	Tool       string       `json:"tool"`
	Version    string       `json:"version"`
	Generation string       `json:"generation,omitempty"`
	IndexState string       `json:"index_state"`
	Commands   []string     `json:"commands"`
	Memory     []bootMemory `json:"memory"`
	Omitted    int          `json:"omitted"`
	More       bool         `json:"more"`
	Recovery   string       `json:"recovery,omitempty"`
	Notice     string       `json:"notice"`
}

func newAgentCmd(version string) *cobra.Command {
	root := &cobra.Command{Use: "agent", Short: "Discover Prowl progressively without loading every schema or skill"}
	var responseBytes int
	boot := &cobra.Command{Use: "boot", Short: "Cheap zero-init capability and memory brief; no source DB, migration, index or model", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if responseBytes < 256 || responseBytes > 1<<20 {
			return fmt.Errorf("response-bytes must be between 256 and 1048576")
		}
		b, err := openCommandBrain(cmd)
		if err != nil {
			return err
		}
		defer b.Close()
		brief := agentBoot{
			Tool: "prowl", Version: version, IndexState: "deferred", Memory: []bootMemory{},
			Commands: []string{
				"capabilities search <intent>", "context search <question>", "find <symbol>", "def <symbol-or-id>",
				"brain recall <question>", "brain show <ref>", "research recall <query>",
				"git status", "git preflight --help", "traverse <path>", "orient",
			},
			Notice: brainNotice + " Code queries index on demand. Boot opens no source DB or model. Use capabilities for remote Git, web and browser tools.",
		}
		if b.Owner.ProjectID == "" {
			brief.IndexState = "unattached"
			brief.Recovery = "prowl brain projects attach PATH"
			return writeBoundedAgentValue(cmd, &brief, responseBytes, func() bool { return false })
		}
		status, err := b.Catalog.Status(cmd.Context(), b.Access(cmd.Context()))
		if err != nil {
			return err
		}
		if status.Enabled {
			result, err := b.Catalog.Recall(cmd.Context(), brain.RecallRequest{Access: b.Access(cmd.Context()), Limit: 3, ResponseBytes: 64 << 10})
			if err != nil {
				return err
			}
			brief.More = result.More
			if result.More {
				brief.Recovery = "prowl brain recall --response-bytes 8192"
			}
			for _, m := range result.Memories {
				v := memoryView(m)
				record := bootMemory{ID: v.Ref, Ref: v.Ref, Summary: v.Summary, Trust: v.Trust, Freshness: v.Freshness, Origin: v.Origin}
				for _, e := range m.Evidence {
					record.Evidence = append(record.Evidence, e.Anchor)
				}
				brief.Memory = append(brief.Memory, record)
			}
		}
		return writeBoundedAgentValue(cmd, &brief, responseBytes, func() bool {
			if len(brief.Memory) == 0 {
				return false
			}
			last := brief.Memory[len(brief.Memory)-1]
			brief.Memory = brief.Memory[:len(brief.Memory)-1]
			brief.Omitted++
			brief.More = true
			brief.Recovery = memoryRecovery(last.Ref, application.SessionID(cmd.Context()))
			return true
		})
	}}
	boot.Flags().IntVar(&responseBytes, "response-bytes", 3072, "complete bootstrap reply byte budget")
	root.AddCommand(boot)
	return root
}
