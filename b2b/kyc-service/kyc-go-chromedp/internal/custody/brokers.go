package custody

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"regexp"
	"sort"
	"time"
)

type Broker struct {
	reference.Broker
	Enabled   bool      `json:"enabled"`
	Reason    string    `json:"reason"`
	UpdatedAt time.Time `json:"updated_at"`
}
type brokerState struct {
	Items map[string]Broker `json:"items"`
}

func BrokerList(ctx context.Context, r store.ManagedRepository) ([]Broker, error) {
	var out []Broker
	e := r.ManagedUpdate(ctx, "brokers", func(raw *json.RawMessage) error {
		var s brokerState
		if e := json.Unmarshal(*raw, &s); e != nil {
			return e
		}
		if s.Items == nil {
			s.Items = map[string]Broker{}
			now := time.Now().UTC() // the time it was recorded (it was left zero until PR 2)
			for _, b := range reference.ConfiguredBrokers() {
				s.Items[b.Code] = Broker{Broker: b, Enabled: true, UpdatedAt: now}
			}
		}
		for _, b := range s.Items {
			out = append(out, b)
		}
		b, e := json.Marshal(s)
		*raw = b
		return e
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, e
}
func SaveBroker(ctx context.Context, r store.ManagedRepository, b Broker) error {
	if !regexp.MustCompile(`^[0-9]{5}$`).MatchString(b.Code) || !regexp.MustCompile(`^[A-Za-z0-9]{5,64}$`).MatchString(b.IntermediaryID) || len(b.Name) < 3 || len(b.Name) > 160 || len(b.Reason) < 8 || len(b.Reason) > 500 {
		return errors.New("broker code, name, CDC intermediary ID and audit reason required")
	}
	if _, e := BrokerList(ctx, r); e != nil {
		return e
	}
	return r.ManagedUpdate(ctx, "brokers", func(raw *json.RawMessage) error {
		var s brokerState
		if e := json.Unmarshal(*raw, &s); e != nil {
			return e
		}
		if old, ok := s.Items[b.Code]; ok && old.IntermediaryID != b.IntermediaryID {
			return errors.New("existing intermediary binding is immutable")
		}
		for code, old := range s.Items {
			if code != b.Code && old.IntermediaryID == b.IntermediaryID {
				return errors.New("intermediary already configured")
			}
		}
		b.UpdatedAt = time.Now().UTC()
		s.Items[b.Code] = b
		v, e := json.Marshal(s)
		*raw = v
		return e
	})
}

// InstallBrokerSource reads durable configuration per lookup, so a separate worker
// process sees admin additions without restart. Fail closed on a database error.
func InstallBrokerSource(r store.ManagedRepository) {
	reference.SetBrokerSource(func() []reference.Broker {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		items, e := BrokerList(ctx, r)
		if e != nil {
			return nil
		}
		out := []reference.Broker{}
		for _, b := range items {
			out = append(out, b.Broker)
		}
		return out
	})
}
