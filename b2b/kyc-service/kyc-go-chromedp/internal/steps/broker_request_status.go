package steps

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// recordBrokerRequest reads page 62's view of the broker request CDC has
// recorded and keeps its status and remarks on the application (owner,
// 2026-10-30: "show the current status of the submission and all remarks, in
// case there is an issue with the application"). CDC's own status, reference
// and section remarks are kept by recordCDC.
//
// Read only. Page 62 is reached by CDC's own link from home or the application
// row (requestViewLink, #363), else by the hub's "Submit Asset Class"
// (navigation, no request; known-issues #252). Never
// "Submit Profile", "Submit Update Request" or anything on page 86 (agreed
// with the submission work, 2026-10-30). It reads only where the broker step
// matters (brokerRequestWorthReading), and a failure is logged without CDC's
// text and never fails the status check.
func recordBrokerRequest(ctx context.Context, st store.Store, sess cgp.Session, instance string, job store.Job, app store.Application, home cgp.ResumeState) {
	rs, ok := st.(store.BrokerRequestStore)
	if !ok {
		return
	}
	// CDC's home row carries its own remarks and status date: kept from the
	// home read already made, no extra CDC traffic.
	for _, row := range home.Applications {
		if err := rs.RecordCDCRemarks(ctx, job.Tenant, job.ApplicationID, strings.TrimSpace(row.Remarks), strings.TrimSpace(row.StatusDate)); err != nil {
			log.Printf("[status] application %s: CDC remarks not saved", job.ApplicationID)
		}
		break
	}
	if app.BrokerCode == "" || !brokerRequestWorthReading(home) {
		return
	}
	url, from := requestViewLink(home, instance)
	if url == "" {
		u, err := cgp.BrokerTagFlow{S: sess}.OpenFromHub(ctx, instance)
		if err != nil {
			log.Printf("[status] application %s: page 62 not opened from the hub", job.ApplicationID)
			return
		}
		url, from = u, "hub"
	}
	log.Printf("[status] application %s: reading page 62 from %s", job.ApplicationID, from)
	items, err := cgp.MapSchema(ctx, sess, url, "P62_", nil)
	if err != nil {
		log.Printf("[status] application %s: page 62 not read", job.ApplicationID)
		return
	}
	req, found := brokerRequestFrom(items)
	if !found {
		log.Printf("[status] application %s: page 62 shows no recorded broker request", job.ApplicationID)
		return
	}
	if err := rs.RecordBrokerRequest(ctx, job.Tenant, job.ApplicationID, req, time.Now()); err != nil {
		log.Printf("[status] application %s: broker request status not saved", job.ApplicationID)
		return
	}
	log.Printf("[status] application %s: broker request read (status set: %v, remarks: %v)", job.ApplicationID, req.Status != "", req.Remarks != "")
}

// requestViewLink picks the address of page 62's request view without pressing
// anything: home's own link, else the broker's application row's button, else
// CDC's row link built from that row (cgp.RequestViewURL; known-issues #363: with
// a Discrepant draft home drew the rows without the button, and the hub had no
// "Submit Asset Class", only "Submit Update", which is never pressed, #258).
// home is already scoped to the application's broker (brokerHome). Empty when
// none applies; the caller then tries the hub.
func requestViewLink(home cgp.ResumeState, instance string) (string, string) {
	if u := home.Links["62"]; u != "" {
		return u, "home"
	}
	for _, row := range home.Applications {
		if strings.Contains(row.ActionURL, "cgp-asset-class") {
			return row.ActionURL, "the application row"
		}
	}
	for _, row := range home.Applications {
		if u, ok := cgp.RequestViewURL(row, instance); ok {
			return u, "the application row's reference"
		}
	}
	return "", ""
}

// brokerRequestWorthReading: page 62 is read when home links it, or CDC's home
// names the intermediary (e.g. "Approval Pending at Intermediary"), a return
// or a rejection, or flags a discrepancy. Otherwise the 30-minute check stays
// one page.
func brokerRequestWorthReading(home cgp.ResumeState) bool {
	if home.Links["62"] != "" || home.HasDiscrepancy() {
		return true
	}
	for _, a := range home.Applications {
		s := strings.ToLower(a.Status)
		if strings.Contains(s, "intermediary") || strings.Contains(s, "reject") || a.IsTBR() {
			return true
		}
	}
	return false
}

// brokerRequestFrom takes the request's status, remarks, status date and
// reference (year-id, as CDC's home shows it, e.g. 2026-144599) from a read of
// page 62's request view (cdcmap.RequestView). found is false when the page is
// not that view (no request recorded yet).
func brokerRequestFrom(items []cgp.PageSchemaItem) (store.BrokerRequest, bool) {
	if !sentRequestView(items) {
		return store.BrokerRequest{}, false
	}
	value := func(id string, max int) string {
		for _, it := range items {
			if it.ID == id {
				v := strings.TrimSpace(it.Display)
				if v == "" {
					v = strings.TrimSpace(it.Value)
				}
				if r := []rune(v); len(r) > max {
					v = string(r[:max])
				}
				return v
			}
		}
		return ""
	}
	r := store.BrokerRequest{
		Status:     value("P62_STATUS", 200),
		Remarks:    value("P62_REJECT_REMARKS", 2000),
		StatusDate: value("P62_STATUS_DATE", 40),
	}
	if year, id := value("P62_TRANSACTION_YEAR", 8), value("P62_TRANSACTION_ID", 40); id != "" {
		r.Reference = id
		if year != "" {
			r.Reference = year + "-" + id
		}
	}
	return r, r.Status != "" || r.Remarks != "" || r.Reference != ""
}
