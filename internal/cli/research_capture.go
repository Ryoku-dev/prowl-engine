package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/research"
	"github.com/spf13/cobra"
)

const captureMax = 256 << 10

type captureStart struct {
	V        int    `json:"v"`
	Session  string `json:"session"`
	Producer string `json:"producer"`
	Kind     string `json:"kind"`
	URL      string `json:"url"`
	Provider string `json:"provider"`
}
type captureResult struct {
	V          int                       `json:"v"`
	Results    []research.ProviderResult `json:"results"`
	Source     evidence.Source           `json:"source"`
	Raw        string                    `json:"raw"`
	Text       string                    `json:"text"`
	Title      string                    `json:"title"`
	Provenance research.Provenance       `json:"provenance"`
}

func newCaptureCmd() *cobra.Command {
	return &cobra.Command{Use: "capture", Hidden: true, Short: "Capture one bounded host result using a two-frame JSONL exchange", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		ctx, cancel := context.WithTimeout(cmd.Context(), 120*time.Second)
		defer cancel()
		enc := json.NewEncoder(cmd.OutOrStdout())
		if err := captureResearch(ctx, cmd.InOrStdin(), enc); err != nil {
			_ = enc.Encode(map[string]any{"v": 1, "error": "capture rejected"})
			return errors.New("research capture rejected")
		}
		return nil
	}}
}

// The child owns the ticket. No bearer token or provider credential crosses
// the pipe. A timeout must also interrupt a host stalled before its next frame.
func captureResearch(ctx context.Context, in io.Reader, enc *json.Encoder) error {
	reader := bufio.NewReaderSize(in, captureMax+1)
	read := func(dst any) error {
		done := make(chan error, 1)
		go func() {
			raw, err := reader.ReadSlice('\n')
			if err != nil || !utf8.Valid(raw) {
				done <- research.ErrInvalid
				return
			}
			done <- decodeFrame(raw, dst)
		}()
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var begin captureStart
	if err := read(&begin); err != nil {
		return err
	}
	if begin.V != 1 || begin.Session == "" || begin.Producer == "" || len(begin.Producer) > 128 {
		return research.ErrInvalid
	}
	if session := application.SessionID(ctx); session != "" && begin.Session != session {
		return research.ErrPolicy
	}
	switch begin.Kind {
	case "search":
		if begin.Provider == "" {
			begin.Provider = begin.Producer
		}
	case "page", "remote":
		u, err := url.Parse(begin.URL)
		if err != nil {
			return research.ErrInvalid
		}
		begin.URL, err = netpolicy.CanonicalURL(u)
		if err != nil {
			return err
		}
	default:
		return research.ErrInvalid
	}
	ctx = application.WithSession(ctx, begin.Session)
	s, a, err := application.OpenResearch(ctx, ".", netpolicy.Policy{})
	if err != nil {
		return err
	}
	defer s.Close()
	ticket, err := s.Begin(ctx, a)
	if err != nil {
		return err
	}
	if err = enc.Encode(map[string]any{"v": 1, "ready": true}); err != nil {
		return err
	}
	var result captureResult
	if err = read(&result); err != nil {
		return err
	}
	if result.V != 1 {
		return research.ErrInvalid
	}
	refs := []string{}
	if begin.Kind == "search" {
		if result.Results == nil {
			return research.ErrInvalid
		}
		records, err := s.IngestResults(ctx, research.IngestResultsRequest{Access: a, Ticket: ticket, Provider: begin.Provider, Library: result.Provenance.Library, Results: result.Results})
		if err != nil {
			return err
		}
		for _, record := range records {
			refs = append(refs, record.Ref)
		}
	} else {
		src := result.Source
		if src.URI == "" {
			src.URI = begin.URL
		}
		u, err := url.Parse(src.URI)
		if err != nil {
			return research.ErrInvalid
		}
		src.URI, err = netpolicy.CanonicalURL(u)
		if err != nil {
			return err
		}
		if src.Kind == "" {
			src.Kind = "host-" + begin.Kind
		}
		if strings.TrimSpace(result.Text) == "" {
			result.Text = result.Raw
		}
		if result.Raw == "" {
			result.Raw = result.Text
		}
		p := result.Provenance
		p.Producer = begin.Producer
		p.RequestedURL = begin.URL
		p.FetchedURL = src.URI
		if p.Version == "" {
			p.Version = "host-result.v1"
		}
		record, err := s.Put(ctx, research.PutRequest{Access: a, Ticket: ticket, Source: src, Raw: []byte(result.Raw), Text: result.Text, Title: result.Title, Provenance: p})
		if err != nil {
			return err
		}
		refs = append(refs, record.Ref)
	}
	return enc.Encode(map[string]any{"v": 1, "retained": len(refs), "refs": refs})
}
