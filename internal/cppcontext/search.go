package cppcontext

import (
	"encoding/json"
	"github.com/neur0map/prowl/internal/cppcommands"
)

// Key ignores response-file paths after expanding their search configuration.
func Key(search cppcommands.Search) string {
	search.ResponseFiles = nil
	b, _ := json.Marshal(search)
	return string(b)
}
