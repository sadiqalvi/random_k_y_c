// Package eventmail sends the Email Studio's emails for KYC events (owner, 2026-11-08): after a CDC
// reading, kyc.cdc_status_changed when CDC's status text changed and kyc.cdc_discrepancy when CDC raised
// a new set of discrepancies. The emails, their wording and whether they are on are made in the Studio;
// without a switched-on email for an event nothing is sent. Only the applicant's verified address is used.
package eventmail

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"strconv"
	"strings"

	"github.com/pypsx/kyc-go-chromedp/internal/mailstudio"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Notifier holds what the worker gives it: the store, its managed repository (send claims) and how to
// find the applicant's verified email (custody.Manager.Contact).
type Notifier struct {
	Store   store.Store
	Repo    store.ManagedRepository
	Contact func(ctx context.Context, tenant, app, cnic string) (email, mobile string)
	Send    func(ctx context.Context, to, subject, text, html, event string, rendered ...mailstudio.StudioMessage) error
}

// CDCReading is the steps.SetCDCReadingHook hook.
func (n Notifier) CDCReading(ctx context.Context, before store.Application, status, ref string, disc json.RawMessage) {
	lines := Discrepancies(disc)
	base := map[string]string{"application_id": before.ID, "name": n.name(ctx, before), "broker": before.BrokerName,
		"cdc_status": status, "cdc_reference": ref}
	if status != "" && status != before.CDCStatus {
		f := copyMap(base)
		f["previous_status"] = before.CDCStatus
		n.emit(ctx, before, "kyc.cdc_status_changed", "status:"+status, f)
	}
	if len(lines) > 0 && strings.Join(lines, "\n") != strings.Join(Discrepancies(before.Discrepancies), "\n") {
		f := copyMap(base)
		f["discrepancies"], f["discrepancy_count"] = strings.Join(lines, "\n"), strconv.Itoa(len(lines))
		n.emit(ctx, before, "kyc.cdc_discrepancy", "disc:"+strings.Join(lines, "\n"), f)
	}
}

// Discrepancies are CDC's correction requests as "Section - Field: note" lines. CDC's resolve link is
// never used: it carries the CNIC and a CDC session id (api.publicDiscrepancies, 2026-10-30).
func Discrepancies(raw json.RawMessage) []string {
	var list []struct {
		Section   string `json:"section"`
		FieldName string `json:"field_name"`
		Note      string `json:"note"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []string
	for _, d := range list {
		where := strings.TrimSpace(strings.Join(nonEmpty(d.Section, d.FieldName), " - "))
		line := strings.TrimSpace(strings.Join(nonEmpty(where, strings.TrimSpace(d.Note)), ": "))
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func (n Notifier) emit(ctx context.Context, app store.Application, event, occurrence string, fields map[string]string) {
	if n.Contact == nil || n.Repo == nil {
		return
	}
	to, _ := n.Contact(ctx, app.Tenant, app.ID, app.CNIC)
	if to == "" {
		return
	}
	ref := app.BrokerCode
	if ref == "" {
		ref = app.BrokerName
	}
	var contacts map[string][]string
	if p, ok := mailstudio.FetchBrokerProfile(ctx, ref); ok {
		fields, contacts = mailstudio.MergeFields(fields, p), p.Contacts
	}
	emails, err := mailstudio.EventEmails(ctx, event, fields, map[string]string{"applicant": to}, contacts)
	if err != nil {
		return
	}
	send := n.Send
	if send == nil {
		send = mailstudio.SendNotice
	}
	for _, m := range emails {
		sum := sha256.Sum256([]byte(app.Tenant + ":" + app.ID + ":" + event + ":" + occurrence + ":" + m.ID))
		key := "email-event:" + hex.EncodeToString(sum[:])
		claimed := false
		// Same durable claim as the completion receipt: one send per occurrence and email, ever;
		// an ambiguous outcome stays UNKNOWN for review and is never retried by itself.
		if e := n.Repo.ManagedUpdate(ctx, key, func(raw *json.RawMessage) error {
			var st struct {
				Status string `json:"status"`
			}
			if err := json.Unmarshal(*raw, &st); err != nil {
				return err
			}
			if st.Status != "" {
				return nil
			}
			*raw, claimed = json.RawMessage(`{"status":"SENDING"}`), true
			return nil
		}); e != nil || !claimed {
			continue
		}
		status := "ACCEPTED"
		if send(ctx, m.To, m.Subject, m.Text, m.HTML, key, m.StudioMessage) != nil {
			status = "UNKNOWN"
		}
		if e := n.Repo.ManagedUpdate(ctx, key, func(raw *json.RawMessage) error {
			*raw, _ = json.Marshal(map[string]string{"status": status})
			return nil
		}); e != nil {
			log.Printf("KYC event email status could not be recorded event=%s", event)
		}
	}
}

func (n Notifier) name(ctx context.Context, a store.Application) string {
	raw, err := n.Store.GetPortalFacts(ctx, a.Tenant, a.ID)
	if err != nil {
		return ""
	}
	nadra, _ := store.FactsFromJSON(raw)["nadra"].(map[string]any)
	s, _ := nadra["full_name"].(string)
	return strings.TrimSpace(s)
}

func copyMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m)+2)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func nonEmpty(xs ...string) []string {
	var out []string
	for _, x := range xs {
		if s := strings.TrimSpace(x); s != "" {
			out = append(out, s)
		}
	}
	return out
}
