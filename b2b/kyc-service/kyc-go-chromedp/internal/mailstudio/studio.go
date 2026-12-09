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
	"strings"
	"time"
)

// The Studio lays out the mail and, since 2026-11-07 (owner), may hold edited wording for it.
// KYC still writes its own wording and sends it as subject/message, plus the mail's values as
// fields; the Studio answers Wording "edited" when it used its edited wording with them. Off,
// unreachable or refused: the caller sends its own wording. Recipients, credentials and delivery
// policy stay with KYC.
type StudioMessage struct {
	Subject        string `json:"subject"`
	Text           string `json:"text"`
	HTML           string `json:"html"`
	DesignRevision int    `json:"design_revision"`
	Wording        string `json:"wording"` // "edited" or "service"
	// Since 2026-11-09: broker contacts to CC, every reply address, the email's files (checkDelivery).
	CC          []string     `json:"cc"`
	ReplyToAll  []string     `json:"reply_to_all"`
	Attachments []Attachment `json:"attachments"`
	Sender      struct {
		From    string `json:"from"`
		ReplyTo string `json:"reply_to"`
	} `json:"sender"`
}

// Edited reports whether the Studio used its edited wording: then Subject and Text are the mail's.
func (m StudioMessage) Edited() bool { return m.Wording == "edited" }

// RenderStudio asks the Studio for one mail. fields are its values (emailstudio templates kyc.*.json
// list them); nil sends none. contacts are the broker's addresses by function; a CC must be one of them.
func RenderStudio(ctx context.Context, name, subject, body string, fields map[string]string, contacts map[string][]string) (StudioMessage, error) {
	var out StudioMessage
	base := strings.TrimRight(os.Getenv("EMAIL_STUDIO_URL"), "/")
	if base == "" {
		return out, errors.New("studio disabled")
	}
	// A presentation outage must not delay an OTP: bounded once, no render retry. Connecting and the
	// answer's first byte keep the 1-second bound (studioClient); reading an answer with attachments
	// (2026-11-09) may take longer, within the caller's own budget (the OTP's 15 seconds).
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if fields == nil {
		fields = map[string]string{}
	}
	if contacts == nil {
		contacts = map[string][]string{}
	}
	raw, _ := json.Marshal(map[string]any{"template": name, "vars": map[string]string{"subject": subject, "message": body},
		"fields": fields, "broker_contacts": contacts})
	req, err := http.NewRequestWithContext(ctx, "POST", base+"/api/render", bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("EMAIL_STUDIO_RENDER_TOKEN"))
	req.Header.Set("Content-Type", "application/json")
	res, err := studioClient.Do(req)
	if err != nil {
		return out, errors.New("studio unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return out, errors.New("studio refused render")
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 24<<20)).Decode(&out); err != nil {
		return StudioMessage{}, errors.New("invalid studio response")
	}
	// KYC's own wording must come back unchanged; edited wording must be a usable subject.
	if out.Edited() {
		if strings.TrimSpace(out.Subject) == "" || len(out.Subject) > 400 || strings.ContainsAny(out.Subject, "\r\n") {
			return StudioMessage{}, errors.New("invalid edited subject")
		}
	} else if out.Subject != subject {
		return StudioMessage{}, errors.New("incomplete studio response")
	}
	if strings.TrimSpace(out.HTML) == "" || out.Text == "" {
		return StudioMessage{}, errors.New("incomplete studio response")
	}
	// Accept only validated addresses on explicitly allowed sending domains.
	if !ValidStudioSender(out) {
		return StudioMessage{}, errors.New("invalid studio sender")
	}
	if err = checkDelivery(&out, contacts); err != nil {
		return StudioMessage{}, err
	}
	return out, nil
}

func ValidStudioSender(m StudioMessage) bool {
	domains := os.Getenv("EMAIL_STUDIO_SENDER_DOMAINS")
	if domains == "" {
		domains = "pypsx.com"
	}
	for _, value := range []string{m.Sender.From, m.Sender.ReplyTo} {
		if strings.ContainsAny(value, "\r\n") {
			return false
		}
		a, e := mail.ParseAddress(value)
		if e != nil {
			return false
		}
		_, domain, ok := strings.Cut(a.Address, "@")
		if !ok {
			return false
		}
		allowed := false
		for _, d := range strings.Split(domains, ",") {
			if strings.EqualFold(strings.TrimSpace(d), domain) {
				allowed = true
			}
		}
		if !allowed {
			return false
		}
	}
	return true
}
