package credentiallineage

import (
	"context"
	"encoding/json"
	"fmt"
)

// The checkpoint stores statistics and references into the raw table, never
// account, email, project, source Auth.ID or payload values. A page rehydrates
// its bounded evidence sketch by primary key; revisions fence those reads.
type historyGroupCheckpoint struct {
	Provider, Index                           string
	Calls, Tokens, FirstMS, LastMS, Malformed int64
	NonOAuth, Overflow                        bool
	ShapeIDs                                  []int64
}

func (f *HistoryScanFile) encodeCheckpoint(highID int64) ([]byte, error) {
	c := historyCheckpoint{Gate: f.Gate, Epoch: f.Epoch, BindingRevision: f.BindingRevision,
		UsageRevision: f.UsageRevision, Cursor: f.Cursor, HighID: highID, Overflow: f.Overflow}
	c.Indexed, c.Chasing, c.TailLimited = f.indexed, f.chasing, f.tailLimited
	c.IndexKeyHash, c.IndexOmitted, c.TailLeft = f.indexKeyHash, f.indexOmitted, f.tailLeft
	for _, g := range f.Groups {
		c.Groups = append(c.Groups, historyGroupCheckpoint{Provider: g.Provider, Index: g.AuthIndex,
			Calls: g.EventCount, Tokens: g.Tokens, FirstMS: g.MinTimestampMS, LastMS: g.MaxTimestampMS,
			Malformed: g.MalformedRawJSONCount, NonOAuth: g.NonOAuth, Overflow: g.Overflow, ShapeIDs: g.shapeIDs})
	}
	return json.Marshal(c)
}

func (f *HistoryScanFile) restoreCheckpoint(ctx context.Context, q HistoryReader, c historyCheckpoint) error {
	f.Cursor, f.HighID, f.Overflow = c.Cursor, c.HighID, c.Overflow
	f.indexed, f.chasing, f.tailLimited = c.Indexed, c.Chasing, c.TailLimited
	f.indexKeyHash, f.indexOmitted, f.tailLeft = c.IndexKeyHash, c.IndexOmitted, c.TailLeft
	var ids []int64
	byID := make(map[int64]*HistoryUsageGroup)
	for _, entry := range c.Groups {
		g := &HistoryUsageGroup{
			UsageEventIdentityGroup: UsageEventIdentityGroup{Provider: entry.Provider, AuthIndex: entry.Index,
				AuthFileSnapshot: f.File, EventCount: entry.Calls, MinTimestampMS: entry.FirstMS,
				MaxTimestampMS: entry.LastMS, MalformedRawJSONCount: entry.Malformed},
			Tokens: entry.Tokens, NonOAuth: entry.NonOAuth, Overflow: entry.Overflow, shapeIDs: entry.ShapeIDs,
		}
		f.Groups = append(f.Groups, g)
		for _, id := range entry.ShapeIDs {
			ids = append(ids, id)
			byID[id] = g
		}
	}
	if len(ids) == 0 {
		return nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := q.QueryContext(ctx, `select `+historyEventColumns+` from usage_events
		where id in (select cast(value as integer) from json_each(?)) and auth_file_snapshot=? order by id`, string(encoded), f.File)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var event historyEvent
		if err := event.scan(rows); err != nil {
			return err
		}
		g := byID[event.id]
		if g == nil || g.Provider != event.provider || g.AuthIndex != event.index {
			return fmt.Errorf("history checkpoint evidence no longer identifies its usage group")
		}
		g.Shapes = append(g.Shapes, event.shape())
		g.addEvidence(event)
		delete(byID, event.id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(byID) != 0 {
		return fmt.Errorf("history checkpoint evidence is missing from its input snapshot")
	}
	return nil
}
