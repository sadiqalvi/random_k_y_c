package mailstudio

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Broker profile in KYC emails (owner, 2026-11-09). The Broker API's admin page holds each broker's
// bank details and contacts by function (b2b/broker-api/brokerportal/backend/profile.go). KYC asks
// for them by the application's broker code or name (GET /v1/internal/broker-profile, with
// KYC_INTERNAL_TOKEN), so its emails can show the broker's details and CC the broker's KYC person.
// The default password and PIN are never given to KYC.

// BrokerProfile is a broker's values (snake_case, e.g. broker_bank_iban) and contacts by function.
type BrokerProfile struct {
	Fields   map[string]string
	Contacts map[string][]string
}

// FetchBrokerProfile asks the Broker API (BROKER_API_INTERNAL_URL) for one broker. Not configured,
// unknown or unreachable: ok is false and the email goes out without broker values or CC.
func FetchBrokerProfile(ctx context.Context, ref string) (BrokerProfile, bool) {
	base := strings.TrimRight(os.Getenv("BROKER_API_INTERNAL_URL"), "/")
	token := os.Getenv("KYC_INTERNAL_TOKEN")
	if base == "" || token == "" || strings.TrimSpace(ref) == "" {
		return BrokerProfile{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/v1/internal/broker-profile?ref="+url.QueryEscape(ref), nil)
	if err != nil {
		return BrokerProfile{}, false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return BrokerProfile{}, false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return BrokerProfile{}, false
	}
	var in struct {
		Fields   map[string]any      `json:"fields"`
		Contacts map[string][]string `json:"contacts"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&in) != nil {
		return BrokerProfile{}, false
	}
	p := BrokerProfile{Fields: map[string]string{}, Contacts: in.Contacts}
	for k, v := range in.Fields {
		if s, ok := v.(string); ok && !strings.HasPrefix(k, "Default") {
			p.Fields[snake(k)] = s
		}
	}
	return p, true
}

// MergeFields adds a broker's values to an email's own (the email's win).
func MergeFields(own map[string]string, p BrokerProfile) map[string]string {
	out := make(map[string]string, len(own)+len(p.Fields))
	for k, v := range p.Fields {
		out[k] = v
	}
	for k, v := range own {
		out[k] = v
	}
	return out
}

func snake(s string) string {
	r := []rune(s)
	var b strings.Builder
	for i, c := range r {
		if unicode.IsUpper(c) && i > 0 && (!unicode.IsUpper(r[i-1]) || (i+1 < len(r) && unicode.IsLower(r[i+1]))) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(c))
	}
	return b.String()
}

// Attachment is a file the Studio attached to an email (base64, as Resend takes it).
type Attachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content"`
	ContentType string `json:"content_type,omitempty"`
}

var safeFilename = regexp.MustCompile(`^[A-Za-z0-9 _.()-]{1,120}\.(pdf|png|jpg|jpeg|docx)$`)

// checkDelivery accepts the Studio's CC only among the contacts KYC sent, reply addresses only the
// sender's reply-to or a CC, and a few named files of allowed types up to 15 MB in all.
func checkDelivery(m *StudioMessage, contacts map[string][]string) error {
	allowed := map[string]bool{}
	for _, list := range contacts {
		for _, a := range list {
			allowed[strings.ToLower(strings.TrimSpace(a))] = true
		}
	}
	seen := map[string]bool{}
	var cc []string
	for _, a := range m.CC {
		a = strings.TrimSpace(a)
		if _, err := mail.ParseAddress(a); err != nil || strings.ContainsAny(a, "\r\n,;<>") || !allowed[strings.ToLower(a)] {
			return errors.New("studio cc is not a broker contact")
		}
		if !seen[strings.ToLower(a)] {
			seen[strings.ToLower(a)] = true
			cc = append(cc, a)
		}
	}
	m.CC = cc
	for _, a := range m.ReplyToAll {
		if !strings.EqualFold(a, m.Sender.ReplyTo) && !seen[strings.ToLower(strings.TrimSpace(a))] {
			return errors.New("studio reply address is not allowed")
		}
	}
	if len(m.Attachments) > 5 {
		return errors.New("too many attachments")
	}
	total := 0
	for _, f := range m.Attachments {
		raw, err := base64.StdEncoding.DecodeString(f.Content)
		if err != nil || !safeFilename.MatchString(f.Filename) || len(raw) == 0 {
			return errors.New("invalid attachment")
		}
		total += len(raw)
	}
	if total > 15<<20 {
		return errors.New("attachments too large")
	}
	return nil
}

// addDelivery puts a Studio message's CC, reply addresses and attachments on a Resend payload.
func addDelivery(payload map[string]any, m StudioMessage, to string) {
	if len(m.ReplyToAll) > 0 {
		payload["reply_to"] = m.ReplyToAll
	}
	var cc []string
	for _, a := range m.CC {
		if !strings.EqualFold(a, to) {
			cc = append(cc, a)
		}
	}
	if len(cc) > 0 {
		payload["cc"] = cc
	}
	if len(m.Attachments) > 0 {
		files := make([]map[string]string, 0, len(m.Attachments))
		for _, f := range m.Attachments {
			files = append(files, map[string]string{"filename": f.Filename, "content": f.Content})
		}
		payload["attachments"] = files
	}
}

// AddDelivery is addDelivery for senders outside this package (custody's code email, owner summaries).
func AddDelivery(payload map[string]any, m StudioMessage, to string) { addDelivery(payload, m, to) }

// studioClient: 1 second to connect and to the answer's first byte, as before attachments; reading a
// large answer may take longer (the caller's context bounds it).
var studioClient = &http.Client{
	Transport:     &http.Transport{DialContext: (&net.Dialer{Timeout: time.Second}).DialContext, ResponseHeaderTimeout: time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}
