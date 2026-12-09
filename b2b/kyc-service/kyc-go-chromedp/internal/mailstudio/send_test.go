package mailstudio

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type captureTransport func(*http.Request) (*http.Response, error)

func (f captureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNoticeNeverBorrowsBrokerKey(t *testing.T) {
	t.Setenv("RESEND_API_KEY", "broker-only")
	t.Setenv("KYC_VERIFICATION_RESEND_KEY", "")
	t.Setenv("KYC_VERIFICATION_FROM", "KYC <kyc@pypsx.com>")
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	calls := 0
	http.DefaultTransport = captureTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if payload["from"] != "pyPSX Broker API <brokerkyc@pypsx.com>" || payload["reply_to"] != "brokerkyc@pypsx.com" {
			t.Fatal("incorrect KYC submission fallback routing")
		}

		if r.URL.String() != "https://api.resend.com/emails" || r.Header.Get("Authorization") != "Bearer kyc-only" {
			t.Errorf("wrong owner or destination")
		}
		if r.Header.Get("Idempotency-Key") != "event-1" {
			t.Error("missing event identity")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"mock"}`)), Header: make(http.Header)}, nil
	})
	if SendNotice(context.Background(), "sample@example.test", "Sample", "Sample", "", "event-1") == nil || calls != 0 {
		t.Fatal("missing KYC key must not send")
	}
	t.Setenv("KYC_VERIFICATION_RESEND_KEY", "kyc-only")
	if err := SendNotice(context.Background(), "sample@example.test", "Sample", "Sample", "", "event-1"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("notice must send once")
	}
}

func TestReplyOverrideIsTestOnly(t *testing.T) {
	t.Setenv("KYC_VERIFICATION_RESEND_KEY", "kyc-key")
	t.Setenv("KYC_VERIFICATION_FROM", "kyc@pypsx.com")
	t.Setenv("EMAIL_STUDIO_TEST_RECIPIENT", "test@example.test")
	t.Setenv("EMAIL_STUDIO_TEST_REPLY_TO", "owner@gmail.com")
	m := StudioMessage{Subject: "Sample", Text: "Sample", HTML: "<p>Sample</p>"}
	m.Sender.From = "pyPSX Broker API KYC <kyc@pypsx.com>"
	m.Sender.ReplyTo = "kyc@pypsx.com"
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	var replies []string
	http.DefaultTransport = captureTransport(func(r *http.Request) (*http.Response, error) {
		var payload map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		var reply string
		json.Unmarshal(payload["reply_to"], &reply)
		replies = append(replies, reply)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`)), Header: make(http.Header)}, nil
	})
	if err := SendTestNotice(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if err := SendNotice(context.Background(), "customer@example.test", m.Subject, m.Text, m.HTML, "", m); err != nil {
		t.Fatal(err)
	}
	if len(replies) != 2 || replies[0] != "owner@gmail.com" || replies[1] != "kyc@pypsx.com" {
		t.Fatal("test reply leaked into normal notices", replies)
	}
}
