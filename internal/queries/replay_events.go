package queries

import (
	"encoding/json"
)

// replayFragmentType is the recorder's split-event marker
// (REPLAY_EVENT_FRAGMENT_TYPE in src/lib/replay.ts).
const replayFragmentType = "umami:rrweb-event-fragment"

// isReplayFragment mirrors isReplayEventFragment.
func isReplayFragment(event any) (id string, index, total int, value string, ok bool) {
	m, isMap := event.(map[string]any)
	if !isMap {
		return "", 0, 0, "", false
	}
	typ, _ := m["type"].(string)
	if typ != replayFragmentType {
		return "", 0, 0, "", false
	}
	data, _ := m["data"].(map[string]any)
	if data == nil {
		return "", 0, 0, "", false
	}
	id, okID := data["id"].(string)
	idxF, okIdx := data["index"].(float64)
	totF, okTot := data["total"].(float64)
	value, okVal := data["value"].(string)
	if !okID || !okIdx || !okTot || !okVal {
		return "", 0, 0, "", false
	}
	if idxF != float64(int(idxF)) || totF != float64(int(totF)) {
		return "", 0, 0, "", false
	}
	index, total = int(idxF), int(totF)
	if index < 0 || index >= total {
		return "", 0, 0, "", false
	}
	return id, index, total, value, true
}

// ReplayEventCount mirrors getReplayEventCount: a fragment group counts once,
// at its index 0.
func ReplayEventCount(events []any) int {
	count := 0
	for _, event := range events {
		if _, index, _, _, ok := isReplayFragment(event); ok {
			if index == 0 {
				count++
			}
			continue
		}
		count++
	}
	return count
}

// RestoreReplayFragments mirrors restoreReplayEventFragments: reassemble split
// events in arrival order, emitting each group when its last part arrives.
type fragmentGroup struct {
	total    int
	values   map[int]string
	received int
}

func RestoreReplayFragments(events []any) []any {
	restored := []any{}
	pending := map[string]*fragmentGroup{}
	for _, event := range events {
		id, index, total, value, ok := isReplayFragment(event)
		if !ok {
			restored = append(restored, event)
			continue
		}
		group := pending[id]
		if group == nil || group.total != total {
			group = &fragmentGroup{total: total, values: map[int]string{}}
			pending[id] = group
		}
		if _, seen := group.values[index]; !seen {
			group.values[index] = value
			group.received++
		}
		if group.received == group.total {
			delete(pending, id)
			serialized := ""
			for i := 0; i < group.total; i++ {
				serialized += group.values[i]
			}
			var event any
			if err := json.Unmarshal([]byte(serialized), &event); err == nil {
				restored = append(restored, event)
			}
		}
	}
	return restored
}
