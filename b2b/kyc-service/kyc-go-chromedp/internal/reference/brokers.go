package reference

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
)

// Broker is a stock broker (CDC intermediary) an applicant can open the account
// with. CDC knows each by two ids:
//
//	Code            page 62's P62_STOCK_BROKER_LIST value (e.g. "00208")
//	IntermediaryID  the element id in CDC's login / registration URLs and
//	                P62_ASSET_ELEMENTID (e.g. "A5YQC6H0LH1IW")
//
// Runtime servers/workers install the durable admin catalogue as a source.
// KYC_BROKERS seeds an empty catalogue; otherwise Alpha is the seed. The code
// is the CDC broker-list value; intermediary_id comes from the broker's verified
// registration link. They are distinct and existing bindings are immutable.
type Broker struct {
	Code           string `json:"code"`
	Name           string `json:"name"`
	IntermediaryID string `json:"intermediary_id"`
}

var defaultBrokers = []Broker{
	{Code: "00208", Name: "ALPHA CAPITAL (PRIVATE) LIMITED", IntermediaryID: "A5YQC6H0LH1IW"},
}

var (
	brokersOnce sync.Once
	brokers     []Broker
)

// Brokers returns the configured brokers; the first is the default.
var sourceMu sync.RWMutex
var brokerSource func() []Broker

func SetBrokerSource(fn func() []Broker) { sourceMu.Lock(); defer sourceMu.Unlock(); brokerSource = fn }
func Brokers() []Broker {
	sourceMu.RLock()
	fn := brokerSource
	sourceMu.RUnlock()
	if fn != nil {
		return fn()
	}
	return ConfiguredBrokers()
}
func ConfiguredBrokers() []Broker {
	brokersOnce.Do(func() {
		brokers = defaultBrokers
		raw := strings.TrimSpace(os.Getenv("KYC_BROKERS"))
		if raw == "" {
			return
		}
		var list []Broker
		if err := json.Unmarshal([]byte(raw), &list); err != nil || len(list) == 0 {
			return
		}
		for i := range list {
			if list[i].Name == "" {
				list[i].Name = stockBrokerName(list[i].Code)
			}
		}
		brokers = list
	})
	return append([]Broker(nil), brokers...)
}

// DefaultBroker is the broker an application uses when none was chosen.
func DefaultBroker() Broker {
	b := Brokers()
	if len(b) == 0 {
		return Broker{}
	}
	return b[0]
}

// BrokerByCode finds a configured broker; ok=false for an unknown code.
func BrokerByCode(code string) (Broker, bool) {
	code = strings.TrimSpace(code)
	for _, b := range Brokers() {
		if b.Code == code {
			return b, true
		}
	}
	return Broker{}, false
}

// stockBrokerName looks a code up in CDC's own broker list.
func stockBrokerName(code string) string {
	opts, err := CatalogOptions("stock_broker_list")
	if err != nil {
		return code
	}
	for _, o := range opts {
		if o.Value == code {
			return o.Label
		}
	}
	return code
}
