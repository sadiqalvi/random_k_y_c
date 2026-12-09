package autorepair

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/pypsx/kyc-go-chromedp/internal/mailstudio"
	"net/http"
	"time"
)

// Email sends the owner's summary through Resend, with the KYC service's
// existing sending key and address (plan 3.7; open point 5: email chosen here,
// the summary is also on the repair row for the admin dashboard).
type Email struct {
	Key, From, To string
	API           string // default https://api.resend.com/emails
	HTTP          *http.Client
}

func (e Email) Notify(ctx context.Context, subject, text string) error {
	if e.Key == "" || e.From == "" || e.To == "" {
		return errors.New("owner email is not configured")
	}
	api := e.API
	if api == "" {
		api = mailstudio.ResendURL()
	}
	payload := map[string]any{"from": "pyPSX Broker API <brokersupport@pypsx.com>", "reply_to": "brokersupport@pypsx.com", "to": []string{e.To}, "subject": subject, "text": text}
	if rendered, err := mailstudio.RenderStudio(ctx, "kyc.cdc_change_summary", subject, text,
		map[string]string{"title": subject, "summary": text}, nil); err == nil {
		if rendered.Edited() {
			payload["subject"], payload["text"] = rendered.Subject, rendered.Text
		}
		payload["html"] = rendered.HTML
		payload["from"] = rendered.Sender.From
		payload["reply_to"] = rendered.Sender.ReplyTo
		mailstudio.AddDelivery(payload, rendered, e.To)
	}
	body, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", api, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+e.Key)
	req.Header.Set("Content-Type", "application/json")
	c := e.HTTP
	if c == nil {
		c = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	res, err := c.Do(req)
	if err != nil {
		return errors.New("owner email delivery failed")
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("owner email refused (HTTP %d)", res.StatusCode)
	}
	return nil
}
