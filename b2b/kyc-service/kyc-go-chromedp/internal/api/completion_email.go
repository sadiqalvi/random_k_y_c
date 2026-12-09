package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/mailstudio"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"log"
	"os"
	"strings"
	"time"
)

// Completion means accepted by pyPSX, not CDC approval (owner 2026-10-30).
// Called only after submission validation and successful durable job creation.
func (s *Server) submissionEmail(ctx context.Context, tenant, id string) {
	if s.managed == nil || os.Getenv("KYC_VERIFICATION_RESEND_KEY") == "" {
		return
	}
	repo, ok := s.st.(store.ManagedRepository)
	if !ok {
		return
	}
	app, e := s.st.GetApplication(ctx, tenant, id)
	if e != nil {
		return
	}
	to, _ := s.managed.Contact(ctx, tenant, id, app.CNIC)
	if to == "" {
		return
	}
	sum := sha256.Sum256([]byte(tenant + ":" + id))
	key := "email-completion:" + hex.EncodeToString(sum[:])
	claimed := false
	e = repo.ManagedUpdate(ctx, key, func(raw *json.RawMessage) error {
		var state struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(*raw, &state); err != nil {
			return err
		}
		if state.Status != "" {
			return nil
		}
		*raw = json.RawMessage(`{"status":"SENDING"}`)
		claimed = true
		return nil
	})
	if e != nil || !claimed {
		return
	}
	// Persisted claim prevents repeat submissions from issuing duplicate receipts.
	// Ambiguous outcomes remain UNKNOWN for review, never silently retried.
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 17*time.Second)
	defer cancel()
	status := "ACCEPTED"
	if SendCompletionEmail(sendCtx, to, key, s.completionFields(ctx, tenant, app), brokerRef(app)) != nil {
		status = "UNKNOWN"
	}
	if e = repo.ManagedUpdate(sendCtx, key, func(raw *json.RawMessage) error {
		*raw, _ = json.Marshal(map[string]string{"status": status})
		return nil
	}); e != nil {
		log.Print("KYC completion email status could not be recorded")
	}
}

// SendCompletionEmail sends the submission receipt (KYC's wording, or the Studio's edit of it) to one
// address. key is the Resend idempotency key. broker is the application's broker code or name: its
// profile adds the broker's values and the contacts the Studio may CC. kyc-fire calls it too.
func SendCompletionEmail(ctx context.Context, to, key string, fields map[string]string, broker string) error {
	var contacts map[string][]string
	if p, ok := mailstudio.FetchBrokerProfile(ctx, broker); ok {
		fields, contacts = mailstudio.MergeFields(fields, p), p.Contacts
	}
	subject := "Your application has been submitted"
	text := "We have successfully received your application. This confirms submission to pyPSX. CDC review and the opening of your brokerage account are separate steps. We will notify you when your broker account is opened."
	var rendered mailstudio.StudioMessage
	html := ""
	if m, err := mailstudio.RenderStudio(ctx, "kyc.completion", subject, text, fields, contacts); err == nil {
		html = m.HTML
		rendered = m
		if m.Edited() {
			subject, text = m.Subject, m.Text
		}
	}
	return mailstudio.SendNotice(ctx, to, subject, text, html, key, rendered)
}

// completionFields are the values the Email Studio's edited wording may use (emailstudio template
// kyc.completion.json). The CNIC is masked to its last four digits: a full CNIC never goes into an
// email (AGENTS.md). Name is NADRA's, empty until it was read.
func (s *Server) completionFields(ctx context.Context, tenant string, app store.Application) map[string]string {
	name := ""
	if raw, err := s.st.GetPortalFacts(ctx, tenant, app.ID); err == nil {
		if nadra, ok := store.FactsFromJSON(raw)["nadra"].(map[string]any); ok {
			name, _ = nadra["full_name"].(string)
		}
	}
	return map[string]string{"application_id": app.ID, "name": strings.TrimSpace(name), "broker": app.BrokerName,
		"cnic_masked": lastFourCNIC(app.CNIC), "cdc_reference": app.CDCReference}
}

// brokerRef names the application's broker for the Broker API's profile lookup: its PSX code, else its name.
func brokerRef(app store.Application) string {
	if strings.TrimSpace(app.BrokerCode) != "" {
		return app.BrokerCode
	}
	return app.BrokerName
}

func lastFourCNIC(cnic string) string {
	var digits []rune
	for _, r := range cnic {
		if r >= '0' && r <= '9' {
			digits = append(digits, r)
		}
	}
	if len(digits) < 4 {
		return ""
	}
	return strings.Repeat("*", len(digits)-4) + string(digits[len(digits)-4:])
}
