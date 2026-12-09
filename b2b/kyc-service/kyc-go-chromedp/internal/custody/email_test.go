package custody

import (
	"bytes"
	"context"
	"errors"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

type emailTransport func(*http.Request) (*http.Response, error)

func (f emailTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestEmailRejectsRedirectAndDoesNotRetry(t *testing.T) {
	calls := 0
	e := Email{Key: "test-only", From: "sender@example.test", HTTP: &http.Client{Transport: emailTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "api.resend.com" || r.Header.Get("Authorization") != "Bearer test-only" {
			t.Fatal("wrong email boundary")
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://untrusted.example.test"}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})}}
	if e.Send(context.Background(), "owner@example.test", "123456") == nil || calls != 1 {
		t.Fatal("redirect followed or retry")
	}
}
func TestLiveVerificationEmailDelivery(t *testing.T) {
	if os.Getenv("KYC_LIVE_EMAIL_TEST") != "true" {
		t.Skip("explicit delivery test opt-in required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	m := &Manager{Repo: store.NewMemory(), Key: []byte(strings.Repeat("t", 32)), Mail: Email{Key: os.Getenv("KYC_VERIFICATION_RESEND_KEY"), From: os.Getenv("KYC_VERIFICATION_FROM")}}
	h, e := m.Handoff(ctx, store.Application{Tenant: "mail-test", ID: "mail-test", CNIC: "4210100000011"})
	if e != nil {
		t.Fatal("handoff setup failed")
	}
	token, e := m.Exchange(ctx, h)
	if e != nil {
		t.Fatal("session setup failed")
	}
	if e = m.Begin(ctx, token, "existing", os.Getenv("KYC_LIVE_EMAIL_TO"), ""); e != nil {
		t.Fatal("provider did not accept verification email")
	}
	t.Log("Provider accepted one verification email. Inbox receipt is a separate check; code was not logged.")
}

func TestEmailTransientRetryKeepsOnePayloadAndIdempotencyKey(t *testing.T) {
	for _, status := range []int{429, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			var first []byte
			key := ""
			e := Email{Key: "test-only", From: "sender@example.test", HTTP: &http.Client{Transport: emailTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				body, _ := io.ReadAll(r.Body)
				if calls == 1 {
					first = body
					key = r.Header.Get("Idempotency-Key")
				} else if !bytes.Equal(body, first) || key == "" || key != r.Header.Get("Idempotency-Key") {
					t.Fatal("retry changed code or deduplication key")
				}
				code := status
				if calls == 2 {
					code = 200
				}
				return &http.Response{StatusCode: code, Header: http.Header{"Retry-After": []string{"0"}}, Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
			})}}
			if err := e.Send(context.Background(), "synthetic@example.test", "123456"); err != nil || calls != 2 {
				t.Fatal("automatic transient retry failed")
			}
		})
	}
}
func TestEmailDoesNotRetryPermanentRejection(t *testing.T) {
	calls := 0
	e := Email{Key: "test-only", From: "sender@example.test", HTTP: &http.Client{Transport: emailTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})}}
	if e.Send(context.Background(), "synthetic@example.test", "123456") == nil || calls != 1 {
		t.Fatal("retried a permanent rejection")
	}
}

type failedMail struct{}

func TestSendLimitReportsActualResetWithoutSending(t *testing.T) {
	m, sender, app, token, now := fixture(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if err := m.Begin(ctx, token, "new", "synthetic@example.test", "03000000000"); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			var limit *SendLimitError
			if err := m.Begin(ctx, token, "new", "synthetic@example.test", "03000000000"); !errors.As(err, &limit) || limit.RetryAfterSeconds != 60 {
				t.Fatalf("cooldown: %v", err)
			}
		}
		*now = now.Add(time.Minute)
	}
	var limit *SendLimitError
	err := m.Begin(ctx, token, "new", "synthetic@example.test", "03000000000")
	if !errors.Is(err, ErrLimited) || !errors.As(err, &limit) || limit.RetryAfterSeconds != 82500 || sender.count != 5 {
		t.Fatalf("daily reset: %v, sends=%d", err, sender.count)
	}
	*now = now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	handoff, err := m.Handoff(ctx, app)
	if err != nil {
		t.Fatal(err)
	}
	token, err = m.Exchange(ctx, handoff)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Begin(ctx, token, "new", "synthetic@example.test", "03000000000"); err != nil || sender.count != 6 {
		t.Fatalf("next day: %v", err)
	}
}

func (failedMail) Send(context.Context, string, string) error {
	return errors.New("synthetic provider failure")
}
func TestFailedDeliveryCannotVerifyOrMasqueradeAsSent(t *testing.T) {
	m, _, _, token, _ := fixture(t)
	m.Mail = failedMail{}
	if !errors.Is(m.Begin(context.Background(), token, "new", "synthetic@example.test", "03000000000"), ErrDelivery) {
		t.Fatal("missing delivery failure")
	}
	v, _ := m.Get(context.Background(), token)
	if v.DeliveryAccepted || v.Digest != "" {
		t.Fatal("unsent challenge remains usable")
	}
	if m.Verify(context.Background(), token, "123456", true) == nil {
		t.Fatal("verified a failed send")
	}
	if !errors.Is(m.Begin(context.Background(), token, "new", "synthetic@example.test", "03000000000"), ErrLimited) {
		t.Fatal("failure bypassed original cooldown")
	}
}

type uncertainMail struct{ code string }

func (m *uncertainMail) Send(_ context.Context, _, code string) error {
	m.code = code
	return ErrDeliveryUncertain
}
func TestCodeArrivingAfterLostProviderResponseStillWorks(t *testing.T) {
	m, _, _, token, _ := fixture(t)
	sender := &uncertainMail{}
	m.Mail = sender
	if !errors.Is(m.Begin(context.Background(), token, "new", "synthetic@example.test", "03000000000"), ErrDelivery) {
		t.Fatal("unknown delivery must not claim sent")
	}
	v, _ := m.Get(context.Background(), token)
	if v.DeliveryAccepted || !v.DeliveryUncertain {
		t.Fatal("lost response incorrectly represented")
	}
	if m.Verify(context.Background(), token, sender.code, true) != nil {
		t.Fatal("code actually received after timeout was discarded")
	}
}

func TestTransportCauseNamesClassOnly(t *testing.T) {
	cases := map[string]error{
		"request_canceled": &url.Error{Op: "Post", URL: "https://api.resend.com/emails", Err: context.Canceled},
		"dns":              &url.Error{Op: "Post", URL: "https://api.resend.com/emails", Err: &net.DNSError{Err: "no such host", Name: "api.resend.com"}},
		"network_dial":     &url.Error{Op: "Post", URL: "https://api.resend.com/emails", Err: &net.OpError{Op: "dial", Err: errors.New("refused")}},
	}
	for want, err := range cases {
		if got := transportCause(err); got != want {
			t.Fatalf("transportCause = %q, want %q", got, want)
		}
	}
}
