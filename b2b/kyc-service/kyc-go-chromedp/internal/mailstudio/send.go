package mailstudio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"time"
)

// ResendURL is where KYC posts mail. RESEND_API_URL replaces Resend only in local staging, where a mail
// catcher stands in for it (b2b/broker-api/emailstudio/staging/mailsink, 2026-11-08); production leaves it unset.
func ResendURL() string {
	if v := strings.TrimSpace(os.Getenv("RESEND_API_URL")); v != "" {
		return v
	}
	return "https://api.resend.com/emails"
}

// SendNotice uses only KYC's key. A stable event key avoids duplicates when a
// response is lost. Unlike verification, lifecycle notices do not create codes.
func SendNotice(ctx context.Context, to, subject, text, html, event string, rendered ...StudioMessage) error {
	return sendNotice(ctx, to, subject, text, html, event, "", rendered...)
}

// SendTestNotice is restricted to the configured test inbox. Reply routing is
// test-only; normal notices and their sender allowlist are unchanged.
func SendTestNotice(ctx context.Context, m StudioMessage) error {
	to := strings.TrimSpace(os.Getenv("EMAIL_STUDIO_TEST_RECIPIENT"))
	if _, err := mail.ParseAddress(to); err != nil {
		return errors.New("test inbox missing")
	}
	if !ValidStudioSender(m) {
		return errors.New("invalid test sender")
	}
	reply := strings.TrimSpace(os.Getenv("EMAIL_STUDIO_TEST_REPLY_TO"))
	if reply != "" {
		if strings.ContainsAny(reply, "\r\n") {
			return errors.New("invalid test reply address")
		}
		a, err := mail.ParseAddress(reply)
		if err != nil {
			return errors.New("invalid test reply address")
		}
		reply = a.Address
	}
	return sendNotice(ctx, to, "[TEST] "+m.Subject, m.Text, m.HTML, "", reply, m)
}

func sendNotice(ctx context.Context, to, subject, text, html, event, testReply string, rendered ...StudioMessage) error {
	key, from := os.Getenv("KYC_VERIFICATION_RESEND_KEY"), os.Getenv("KYC_VERIFICATION_FROM")
	if key == "" || from == "" || to == "" {
		return errors.New("KYC email not configured")
	}
	payload := map[string]any{"from": "pyPSX Broker API <brokerkyc@pypsx.com>", "reply_to": "brokerkyc@pypsx.com", "to": []string{to}, "subject": subject, "text": text}
	if html != "" {
		payload["html"] = html
	}
	if len(rendered) > 0 && ValidStudioSender(rendered[0]) {
		payload["from"] = rendered[0].Sender.From
		payload["reply_to"] = rendered[0].Sender.ReplyTo
		m := rendered[0]
		if testReply != "" {
			m.CC, m.ReplyToAll = nil, nil // a test goes only to the test inbox; its files are kept
		}
		addDelivery(payload, m, to)
	}
	if testReply != "" {
		payload["reply_to"] = testReply
	}
	raw, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", ResendURL(), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	if event != "" {
		req.Header.Set("Idempotency-Key", event)
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("KYC email outcome unknown")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return errors.New("KYC email refused")
	}
	return nil
}
