package api

import (
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"net/http"
	"time"
)

func (s *Server) managedBrokers(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.st.(store.ManagedRepository)
	if !ok {
		writeErr(w, 503, "PYPSX-2901", "broker configuration unavailable")
		return
	}
	if r.Method == "POST" {
		var b custody.Broker
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&b) != nil {
			writeErr(w, 422, "PYPSX-2419", "invalid broker configuration")
			return
		}
		if e := custody.SaveBroker(r.Context(), repo, b); e != nil {
			writeErr(w, 422, "PYPSX-2419", e.Error())
			return
		}
	}
	items, e := custody.BrokerList(r.Context(), repo)
	if e != nil {
		writeErr(w, 503, "PYPSX-2901", "broker configuration unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"brokers": items})
}

// partnerBroker is a broker as GET /v1/kyc/brokers gives it: updated_at only when known.
// Brokers seeded before PR 2 were stored with a zero time ("0001-01-01T00:00:00Z", audit B7);
// the outer field wins over the embedded one in encoding/json.
type partnerBroker struct {
	custody.Broker
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

func (s *Server) availableBrokers(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.st.(store.ManagedRepository)
	if !ok {
		writeErr(w, 503, "PYPSX-2901", "broker configuration unavailable")
		return
	}
	items, e := custody.BrokerList(r.Context(), repo)
	if e != nil {
		writeErr(w, 503, "PYPSX-2901", "broker catalogue unavailable")
		return
	}
	out := []partnerBroker{}
	for _, b := range items {
		if b.Enabled {
			b.Reason = ""
			pb := partnerBroker{Broker: b}
			if !b.UpdatedAt.IsZero() {
				t := b.UpdatedAt
				pb.UpdatedAt = &t
			}
			out = append(out, pb)
		}
	}
	writeJSON(w, 200, map[string]any{"brokers": out})
}
