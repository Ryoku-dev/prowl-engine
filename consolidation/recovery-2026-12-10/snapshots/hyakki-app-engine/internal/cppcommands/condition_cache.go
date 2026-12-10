package cppcommands

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/json"
)

type conditionEntry struct {
	key    [32]byte
	values []int8
	cost   int
}

// ConditionCache reuses line states within one traversal and bounds retained data.
// Each file key must retain the same immutable source until the cache is discarded.
type ConditionCache struct {
	maxBytes, used int
	entries        map[[32]byte]*list.Element
	order          list.List
}

func NewConditionCache(maxBytes int) *ConditionCache {
	return &ConditionCache{maxBytes: maxBytes, entries: make(map[[32]byte]*list.Element)}
}
func (c *ConditionCache) At(ctx context.Context, file string, source []byte, line int, cmd Search) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if source == nil || line < 1 {
		return 0, nil
	}
	cmd.ResponseFiles = nil
	encoded, err := json.Marshal(cmd)
	if err != nil {
		return 0, err
	}
	h := sha256.New()
	_, _ = h.Write([]byte(file))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(encoded)
	var key [32]byte
	copy(key[:], h.Sum(nil))
	if item := c.entries[key]; item != nil {
		c.order.MoveToFront(item)
		values := item.Value.(conditionEntry).values
		if line > len(values) {
			return 0, nil
		}
		return int(values[line-1]), nil
	}
	values, err := conditionLines(ctx, source, cmd)
	if err != nil {
		return 0, err
	}
	cost := len(values) + 96
	if cost <= c.maxBytes {
		for c.used+cost > c.maxBytes {
			item := c.order.Back()
			entry := item.Value.(conditionEntry)
			delete(c.entries, entry.key)
			c.used -= entry.cost
			c.order.Remove(item)
		}
		item := c.order.PushFront(conditionEntry{key: key, values: values, cost: cost})
		c.entries[key] = item
		c.used += cost
	}
	if line > len(values) {
		return 0, nil
	}
	return int(values[line-1]), nil
}
