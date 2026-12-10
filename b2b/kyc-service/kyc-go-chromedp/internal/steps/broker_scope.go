package steps

import (
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/kycstate"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"strings"
)

// Broker-scoped status prevents another broker's approval from approving this
// application. Untagged global profile drafts cannot prove a broker relationship.
// Notes CDC keeps listing after the corrected profile was sent go first, while the
// profile card that tells them apart is still there (cgp.NotesOpen, 2026-12-10).
func brokerHome(home cgp.ResumeState, app store.Application) cgp.ResumeState {
	home = home.OpenNotesOnly()
	if app.BrokerCode == "" {
		return home
	} // historical untagged applications/tests
	broker, known := reference.BrokerByCode(app.BrokerCode)
	out := home
	out.Applications = nil
	out.ProfileDrafts = nil
	if !known {
		return out
	}
	for _, row := range home.Applications {
		if row.ElementID == broker.IntermediaryID || row.ElementID == broker.Code || (row.ElementName != "" && strings.EqualFold(strings.TrimSpace(row.ElementName), broker.Name)) {
			out.Applications = append(out.Applications, row)
		}
	}
	return out
}

// otherBroker (#510, Phase B1, owner 2026-11-30) tells an application with another
// broker apart: kycstate.ElsewherePending when one waits for CDC's approval
// ("Approval Pending at Intermediary", "Submitted", "In Process", TBR, or a
// submitted profile with no broker row), since CDC takes no second broker's
// application until the first is approved; kycstate.ElsewhereOpened when CDC
// approved one ("Account Opened"), so the approved account is connected to this
// broker; "" when this broker already has a row (its own status decides), or there
// is none elsewhere. A pending one wins over an opened one: CDC still holds a
// pending application.
func otherBroker(home cgp.ResumeState, app store.Application) string {
	if app.BrokerCode == "" || len(brokerHome(home, app).Applications) > 0 {
		return ""
	}
	pending, opened := false, false
	for _, row := range home.Applications {
		switch {
		case row.IsApproved():
			opened = true
		case row.IsSubmitted() || inProcess(row.Status):
			pending = true
		}
	}
	for _, p := range home.ProfileDrafts {
		if p.IsSubmitted() || inProcess(p.Status) {
			pending = true
		}
	}
	switch {
	case pending:
		return kycstate.ElsewherePending
	case opened:
		return kycstate.ElsewhereOpened
	}
	return ""
}

// inProcess: CDC's "In Process" (the owner's list, 2026-11-30), which
// cgp.ApplicationRow.IsSubmitted does not name.
func inProcess(status string) bool {
	return strings.Contains(strings.ToLower(status), "in process")
}

func hasPriorBrokerApplication(home cgp.ResumeState) bool {
	if home.HasSubmittedApplication() {
		return true
	}
	for _, row := range home.Applications {
		if row.IsApproved() {
			return true
		}
	}
	return false
}
