package mailstudio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/mail"
	"os"
	"regexp"
	"strings"
	"time"
)

// Events (owner, 2026-11-08). KYC announces an event (b2b/broker-api/emailstudio/studio/events.json)
// with its values and the addresses of the people it concerns; the Studio answers with every
// switched-on email made for it, rendered. Without the Studio nothing is sent: these emails exist
// only there.

// CustomID is the id of an email made in the Studio for a KYC event.
var CustomID = regexp.MustCompile(`^kyc\.c_[a-z0-9_]{1,40}$`)

// EventEmail is one rendered email for an event.
type EventEmail struct {
	ID        string `json:"id"`
	To        string `json:"to"`
	Recipient string `json:"recipient"`
	StudioMessage
}

// EventEmails asks the Studio which emails go out for event. recipients maps the event's roles to
// addresses KYC holds; an email to any other address is dropped.
func EventEmails(ctx context.Context, event string, fields, recipients map[string]string, contacts map[string][]string) ([]EventEmail, error) {
	base := strings.TrimRight(os.Getenv("EMAIL_STUDIO_URL"), "/")
	if base == "" {
		return nil, errors.New("studio disabled")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second) // 3 s before attachments (2026-11-09)
	defer cancel()
	if contacts == nil {
		contacts = map[string][]string{}
	}
	raw, _ := json.Marshal(map[string]any{"event": event, "fields": fields, "recipients": recipients, "broker_contacts": contacts})
	req, err := http.NewRequestWithContext(ctx, "POST", base+"/api/event", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("EMAIL_STUDIO_RENDER_TOKEN"))
	req.Header.Set("Content-Type", "application/json")
	res, err := studioClient.Do(req)
	if err != nil {
		return nil, errors.New("studio unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, errors.New("studio refused event")
	}
	var out struct {
		Emails []EventEmail `json:"emails"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&out) != nil {
		return nil, errors.New("invalid studio response")
	}
	allowed := map[string]bool{}
	for _, a := range recipients {
		allowed[strings.ToLower(strings.TrimSpace(a))] = true
	}
	var emails []EventEmail
	for _, m := range out.Emails {
		if _, e := mail.ParseAddress(m.To); e != nil || !allowed[strings.ToLower(m.To)] || !CustomID.MatchString(m.ID) {
			continue
		}
		if strings.TrimSpace(m.Subject) == "" || strings.ContainsAny(m.Subject, "\r\n") || m.HTML == "" || m.Text == "" || !ValidStudioSender(m.StudioMessage) {
			continue
		}
		if checkDelivery(&m.StudioMessage, contacts) != nil {
			continue
		}
		emails = append(emails, m)
	}
	return emails, nil
}
