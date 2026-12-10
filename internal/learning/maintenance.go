package learning

import (
	"os"
	"time"
)

// reclaimExpired bounds foreground cleanup and never removes accepted documents.
func reclaimExpired(root *os.Root, records []Record, now time.Time) ([]Record, []string, error) {
	live := make([]Record, 0, len(records))
	var removed []string
	for _, record := range records {
		expires, err := time.Parse(time.RFC3339, record.ExpiresAt)
		if err == nil && !now.Before(expires) && len(removed) < 16 {
			if err := root.Remove("learned/" + record.ID + ".md"); err != nil && !os.IsNotExist(err) {
				return nil, removed, err
			}
			removed = append(removed, record.ID)
		} else {
			live = append(live, record)
		}
	}
	return live, removed, nil
}

func sameEvidence(left, right []Evidence) bool {
	if len(left) != len(right) {
		return false
	}
	matched := map[Evidence]int{}
	for _, e := range left {
		matched[e]++
	}
	for _, e := range right {
		if matched[e] == 0 {
			return false
		}
		matched[e]--
	}
	return true
}
