package worker

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
)

// A host supervisor can detect stale routing without a panel password.
// Do not serialize provider messages, account IDs, tokens or raw quota errors.
type routingHealth struct {
	Enabled    bool  `json:"enabled"`
	Polled     int64 `json:"polled"`
	Applied    int64 `json:"applied"`
	Paused     bool  `json:"paused"`
	Accounts   int   `json:"accounts"`
	Rejected   int   `json:"rejected"`
	Unknown    int   `json:"unknown"`
	Limited    int   `json:"limited"`
	OutOfOrder bool  `json:"out_of_order"`
}

func summarizeRouting(s RoutingStatus) routingHealth {
	h := routingHealth{Enabled: s.Enabled, Polled: s.LastPollAtMS, Applied: s.LastAppliedAtMS, Paused: s.LastError != "", Accounts: len(s.Order)}
	var last int64
	for i, a := range s.Order {
		if i > 0 && a.Priority >= s.Order[i-1].Priority {
			h.OutOfOrder = true
		}
		if a.QuotaUnknown {
			h.Unknown++
		}
		switch a.QuotaErrorStatus {
		case 401, 403:
			h.Rejected++
		case 429:
			h.Limited++
		}
		if !a.Pinned && !a.QuotaUnknown && a.CycleEndMS != nil && a.UsedPercent != nil && *a.UsedPercent < 100 {
			reset := *a.CycleEndMS / 1000
			if reset < last {
				h.OutOfOrder = true
			}
			last = reset
		}
	}
	return h
}

func reportRoutingHealth(provider string) {
	dir := os.Getenv("USAGE_DATA_DIR")
	if dir == "" {
		return
	}
	s, ok := CurrentRoutingStatus()[provider]
	if !ok {
		return
	}
	if err := writeRoutingHealth(filepath.Join(dir, provider+"-routing-health.json"), summarizeRouting(s)); err != nil {
		log.Printf("[%s] could not write routing health", provider)
	}
}

func writeRoutingHealth(path string, h routingHealth) error {
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".routing-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}
