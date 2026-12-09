package steps

import (
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"testing"
)

func TestAnotherBrokersApprovalDoesNotCompleteTarget(t *testing.T) {
	broker := reference.DefaultBroker()
	app := store.Application{BrokerCode: broker.Code}
	home := cgp.ResumeState{Applications: []cgp.ApplicationRow{{ElementID: "OTHER-BROKER", Status: "Account Opened"}, {ElementID: broker.IntermediaryID, Status: "Approval Pending at Intermediary"}}}
	scoped := brokerHome(home, app)
	status, _, _ := InterpretHomeStatus(scoped)
	if len(scoped.Applications) != 1 || status != "" {
		t.Fatal("other broker approval attributed to target", status)
	}
	home.Applications = home.Applications[:1]
	scoped = brokerHome(home, app)
	if len(scoped.Applications) != 0 {
		t.Fatal("unknown relationship matched")
	}
}
