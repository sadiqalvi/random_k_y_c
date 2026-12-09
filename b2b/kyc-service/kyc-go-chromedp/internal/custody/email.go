package custody

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/pypsx/kyc-go-chromedp/internal/branding"
	"github.com/pypsx/kyc-go-chromedp/internal/mailstudio"
	"io"
	"log"
	"net"
	"net/http"
	"net/mail"
	"strconv"
	"time"
)

// Email never follows redirects. One bounded transient retry uses the exact same
// payload and Resend idempotency key, so a lost response cannot create two codes.
// Both attempts consume one reserved send allowance; failures still consume it.
var ErrDeliveryUncertain = errors.New("verification delivery outcome is unknown")

type Email struct {
	Key, From string
	HTTP      *http.Client
}

func (e Email) Send(ctx context.Context, to, code string) error { return e.send(ctx, to, code, "") }

// BrandedSender sends the code in a partner's name (Stage 3, Step 3a.5): the person started
// on the partner's branded page, so the email names that partner. pyPSX stays named as the
// sender and the holder of the data (H11).
type BrandedSender interface {
	SendBranded(ctx context.Context, to, code, partner string) error
}

// SendBranded is Send with the partner's display name, checked again here
// (branding.DisplayName: one line, Latin letters, never a lookalike of pyPSX, CDC or a
// regulator). A name that fails the check sends the plain pyPSX email.
func (e Email) SendBranded(ctx context.Context, to, code, partner string) error {
	name, why := branding.DisplayName(partner)
	if why != "" {
		name = ""
	}
	return e.send(ctx, to, code, name)
}

func (e Email) send(ctx context.Context, to, code, partner string) error {
	if e.Key == "" || e.From == "" {
		return errors.New("verification email is not configured")
	}
	// Rendering shares the existing 15-second budget; adding presentation must not extend the OTP send deadline.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	subject := "Your pyPSX verification code"
	text := "Your pyPSX verification code is " + code + ". It expires in 10 minutes. Do not share it with a partner or support agent."
	if partner != "" {
		subject = "Your " + partner + " verification code"
		text = "Your verification code for " + partner + " is " + code + ". It expires in 10 minutes. Do not share it with anyone, including support agents.\n\n" +
			"pyPSX verifies your identity and opens your CDC account for " + partner + ". pyPSX holds your application data: https://pypsx.com/privacy"
	}
	payload := map[string]any{"from": "pyPSX Broker API <brokersupport@pypsx.com>", "reply_to": "brokersupport@pypsx.com", "to": []string{to}, "subject": subject, "text": text}
	fields := map[string]string{"code": code, "minutes": "10", "partner": partner}
	// No broker contacts: a verification code is never CC'd to anyone (any CC from the Studio is refused).
	if rendered, err := mailstudio.RenderStudio(ctx, "kyc.verification_code", subject, text, fields, nil); err == nil {
		if rendered.Edited() {
			payload["subject"], payload["text"] = rendered.Subject, rendered.Text
		}
		payload["html"] = rendered.HTML
		payload["from"] = rendered.Sender.From
		payload["reply_to"] = rendered.Sender.ReplyTo
		mailstudio.AddDelivery(payload, rendered, to)
	}
	if partner != "" {
		// "Acme via pyPSX" <the sender's address>: the address and the reply-to stay pyPSX's.
		if from, ok := payload["from"].(string); ok {
			if a, err := mail.ParseAddress(from); err == nil {
				payload["from"] = (&mail.Address{Name: partner + " via pyPSX", Address: a.Address}).String()
			}
		}
	}
	body, _ := json.Marshal(payload)

	// Resend documents replay protection for POST /emails with Idempotency-Key:
	// https://resend.com/changelog/idempotency-keys . Keep it unchanged on retry.
	deliveryKey := "kyc-verification-" + Token()

	c := &http.Client{Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if e.HTTP != nil {
		c.Transport = e.HTTP.Transport
	}
	uncertain := false
	failure := func() error {
		if uncertain {
			return ErrDeliveryUncertain
		}
		return errors.New("verification delivery unavailable")
	}
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "POST", mailstudio.ResendURL(), bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+e.Key)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", deliveryKey)
		started := time.Now()
		resp, err := c.Do(req)
		// Never log request bodies, recipients, codes, credentials or provider bodies.
		// The cause is a fixed class, not err.Error(): a proxy error can carry its URL.
		if err != nil {
			log.Printf("kyc email attempt=%d outcome=transport_failure cause=%s elapsed_ms=%d", attempt+1, transportCause(err), time.Since(started).Milliseconds())
		}
		uncertain = uncertain || err != nil
		retry := err != nil
		pause := 500 * time.Millisecond
		if err == nil {
			log.Printf("kyc email attempt=%d http_status=%d", attempt+1, resp.StatusCode)
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			uncertain = uncertain || resp.StatusCode >= 500
			retry = resp.StatusCode == 429 || resp.StatusCode >= 500
			if resp.StatusCode == 429 {
				pause = time.Second
				if after := resp.Header.Get("Retry-After"); after != "" {
					seconds, parseErr := strconv.Atoi(after)
					if parseErr != nil || seconds < 0 || seconds > 2 {
						return failure()
					}
					pause = time.Duration(seconds) * time.Second
				}
			}
		}
		if !retry || attempt == 1 {
			return failure()
		}
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return failure()
		case <-timer.C:
		}
	}
	return failure()
}

// transportCause names why a send never got an HTTP answer, without any value
// from the request. Added 2026-10-27: the local log showed only
// "transport_failure" twice in under a second while Resend was reachable.
func transportCause(err error) string {
	var dns *net.DNSError
	var op *net.OpError
	var cert *tls.CertificateVerificationError
	var timeout interface{ Timeout() bool }
	switch {
	case errors.Is(err, context.Canceled):
		return "request_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &cert):
		return "tls_certificate"
	case errors.As(err, &op):
		return "network_" + op.Op
	case errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	}
	return fmt.Sprintf("other_%T", errors.Unwrap(err))
}
