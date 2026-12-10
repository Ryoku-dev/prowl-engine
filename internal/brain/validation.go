package brain

import (
	"context"
	"encoding/hex"
	"unicode"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/learning"
)

func envelopeText(s string, max int) bool {
	if len(s) > max || !utf8.ValidString(s) || validateBytes([]byte(s)) != nil {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
func observationEnvelope(o Observation) error {
	if !envelopeText(o.SessionID, 1024) || !envelopeText(o.Origin.Revision, 256) || !envelopeText(o.Origin.Root, 4096) {
		return ErrInvalid
	}
	if o.Admission != "" {
		if len(o.Admission) != 48 {
			return ErrInvalid
		}
		if _, e := hex.DecodeString(o.Admission); e != nil {
			return ErrInvalid
		}
	}
	return nil
}
func (c *Catalog) automaticExcluded(ctx context.Context, o Owner) (bool, error) {
	var cfg learning.Config
	var e error
	if validOwner(o) {
		cfg, e = c.config(ctx, o)
	} else {
		cfg, e = learning.LoadConfigContext(ctx, "")
	}
	return !cfg.Enabled, e
}
