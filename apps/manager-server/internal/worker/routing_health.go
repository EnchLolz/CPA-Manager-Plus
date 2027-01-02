package worker

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
)

// A host supervisor can detect stale routing without a panel password.
// Do not serialize provider messages, account IDs, tokens or raw quota errors.
type fableHealth struct {
	Checked  int64 `json:"checked"`
	Failed   bool  `json:"failed"`
	Observed int   `json:"observed"`
	Rejected int   `json:"rejected"`
	Weekly   int   `json:"weekly"`
	Credits  int   `json:"credits"`
	Session  int   `json:"session"`
	Mismatch int   `json:"mismatch"`
}

type routingHealth struct {
	Fable      *fableHealth `json:"fable,omitempty"`
	Enabled    bool         `json:"enabled"`
	Polled     int64        `json:"polled"`
	Applied    int64        `json:"applied"`
	Paused     bool         `json:"paused"`
	Accounts   int          `json:"accounts"`
	Rejected   int          `json:"rejected"`
	Unknown    int          `json:"unknown"`
	Limited    int          `json:"limited"`
	OutOfOrder bool         `json:"out_of_order"`
}

func summarizeRouting(s RoutingStatus) routingHealth {
	h := routingHealth{Enabled: s.Enabled, Polled: s.LastPollAtMS, Applied: s.LastAppliedAtMS, Paused: s.LastError != "", Accounts: len(s.Order)}
	if s.fableChecked > 0 {
		h.Fable = &fableHealth{Checked: s.fableChecked, Failed: s.fableFailed}
	}
	var last int64
	hasOrdered := false
	var lastTier int
	var lastKey int64
	for i, a := range s.Order {
		if f, q := h.Fable, a.Fable; f != nil && q != nil {
			if q.Remaining != nil || q.Block != "" {
				f.Observed++
			}
			if q.missing {
				f.Mismatch++
			}
			if q.rejected {
				f.Rejected++
				switch q.Block {
				case "weekly":
					f.Weekly++
					if q.Remaining == nil || *q.Remaining != 0 || q.ResetMS <= s.fableChecked {
						f.Mismatch++
					}
				case "credits":
					f.Credits++
					if q.Remaining != nil {
						f.Mismatch++
					}
				case "session":
					f.Session++
					if q.BlockedUntilMS <= s.fableChecked {
						f.Mismatch++
					}
				default:
					f.Mismatch++
				}
			}
		}
		if i > 0 {
			prev := s.Order[i-1]
			balanced := a.Share > 0 && prev.Share > 0
			if a.Priority > prev.Priority || (a.Priority == prev.Priority && !balanced) {
				h.OutOfOrder = true
			}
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
		if !a.Pinned {
			if a.orderChecked {
				if hasOrdered && (a.orderTier < lastTier || (a.orderTier == lastTier && a.orderKey < lastKey)) {
					h.OutOfOrder = true
				}
				hasOrdered = true
				lastTier = a.orderTier
				lastKey = a.orderKey
			} else if !a.QuotaUnknown && a.CycleEndMS != nil && a.UsedPercent != nil && *a.UsedPercent < 100 {
				reset := *a.CycleEndMS / 1000
				if reset < last {
					h.OutOfOrder = true
				}
				last = reset
			}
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
