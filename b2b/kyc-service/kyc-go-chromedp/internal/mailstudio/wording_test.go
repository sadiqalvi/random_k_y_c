package mailstudio

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEditedWordingContract(t *testing.T) {
	var seen map[string]any
	reply := map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&seen)
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer server.Close()
	t.Setenv("EMAIL_STUDIO_URL", server.URL)
	sender := map[string]string{"from": "pyPSX <brokerkyc@pypsx.com>", "reply_to": "brokerkyc@pypsx.com"}

	reply = map[string]any{"subject": "Submitted app_1", "text": "Edited", "html": "<p>x</p>", "wording": "edited", "sender": sender}
	got, err := RenderStudio(context.Background(), "kyc.completion", "Service", "Service text", map[string]string{"application_id": "app_1"}, nil)
	if err != nil || !got.Edited() || got.Subject != "Submitted app_1" {
		t.Fatalf("%v %+v", err, got)
	}
	if seen["fields"].(map[string]any)["application_id"] != "app_1" {
		t.Fatalf("fields not sent: %v", seen)
	}

	reply = map[string]any{"subject": "Other", "text": "t", "html": "<p>x</p>", "wording": "service", "sender": sender}
	if _, err := RenderStudio(context.Background(), "kyc.completion", "Service", "t", nil, nil); err == nil {
		t.Fatal("changed service subject accepted")
	}
	reply = map[string]any{"subject": "a\nBcc: x@evil.test", "text": "t", "html": "<p>x</p>", "wording": "edited", "sender": sender}
	if _, err := RenderStudio(context.Background(), "kyc.completion", "Service", "t", nil, nil); err == nil {
		t.Fatal("header injection accepted")
	}
}
