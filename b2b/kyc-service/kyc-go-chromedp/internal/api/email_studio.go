package api

import (
	"encoding/json"
	"github.com/pypsx/kyc-go-chromedp/internal/mailstudio"
	"net/http"
	"net/mail"
	"os"
	"strings"
)

func (s *Server) emailStudioTest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Template string                   `json:"template"`
		Message  mailstudio.StudioMessage `json:"message"`
	}
	// Up to 24 MB: a test email carries the files attached in the Studio (2026-11-09).
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 24<<20)).Decode(&in) != nil {
		writeErr(w, 400, "PYPSX-2413", "Invalid test message")
		return
	}
	// kyc.c_*: an email made in the Studio for a KYC event (owner, 2026-11-08); it still goes only to the test inbox.
	if in.Template != "kyc.verification_code" && in.Template != "kyc.completion" && in.Template != "kyc.cdc_change_summary" &&
		!mailstudio.CustomID.MatchString(in.Template) {
		writeErr(w, 400, "PYPSX-2413", "Unknown template")
		return
	}
	to := strings.TrimSpace(os.Getenv("EMAIL_STUDIO_TEST_RECIPIENT"))
	if _, err := mail.ParseAddress(to); err != nil {
		writeErr(w, 503, "PYPSX-2901", "Test inbox is not configured")
		return
	}
	if in.Message.Subject == "" || strings.ContainsAny(in.Message.Subject, "\r\n") {
		writeErr(w, 400, "PYPSX-2413", "Invalid subject")
		return
	}
	if err := mailstudio.SendTestNotice(r.Context(), in.Message); err != nil {
		writeErr(w, 503, "PYPSX-2901", "Test email could not be sent")
		return
	}
	writeJSON(w, 200, map[string]any{"to": to, "subject": "[TEST] " + in.Message.Subject})
}
