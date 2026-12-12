package research

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/brain"
)

// Ref is a qualified recovery locator. Possessing one never bypasses Access,
// the request's pinned session, live privacy revision, expiry, or replay gates.
type Ref struct {
	Owner     brain.Owner `json:"owner"`
	SessionID string      `json:"session_id,omitempty"`
	ID        string      `json:"id"`
}

func (r Ref) String() string {
	return "research:v1/" + url.PathEscape(r.Owner.ProjectID) + "/" + url.PathEscape(r.Owner.WorktreeID) + "/" + url.PathEscape(r.SessionID) + "/" + r.ID
}
func ParseRef(text string) (Ref, error) {
	var r Ref
	if !strings.HasPrefix(text, "research:v1/") {
		return r, ErrInvalid
	}
	parts := strings.Split(strings.TrimPrefix(text, "research:v1/"), "/")
	if len(parts) != 4 {
		return r, ErrInvalid
	}
	for i := range 3 {
		value, err := url.PathUnescape(parts[i])
		if err != nil {
			return r, ErrInvalid
		}
		parts[i] = value
	}
	r = Ref{Owner: brain.Owner{ProjectID: parts[0], WorktreeID: parts[1]}, SessionID: parts[2], ID: parts[3]}
	if !validOwner(r.Owner) || !validSession(r.SessionID) || !idValid(r.ID) || r.String() != text {
		return Ref{}, ErrInvalid
	}
	return r, nil
}
func validSession(session string) bool {
	if len(session) > 1024 || !utf8.ValidString(session) {
		return false
	}
	for _, r := range session {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
func reference(a Access, id string) string {
	return (Ref{Owner: a.Owner, SessionID: a.SessionID, ID: id}).String()
}
