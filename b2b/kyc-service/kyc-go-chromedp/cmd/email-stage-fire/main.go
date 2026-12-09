// email-stage-fire sends every KYC email through the real sending code with fake data, for the local
// email staging stack only (b2b/broker-api/emailstudio/staging, owner 2026-11-08): the verification
// code, the submission receipt, the owner's CDC change summary, and the Email Studio's event emails
// after a fake CDC reading (status changed, discrepancies raised). Each run is a new fake application,
// so event emails are sent again.
//
// It refuses to run unless RESEND_API_URL points at the stack's mail catcher, so the fake address
// (applicant@stage.example) can never reach the real Resend.
package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/api"
	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/eventmail"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func main() {
	target := os.Getenv("RESEND_API_URL")
	if target == "" || strings.Contains(target, "resend.com") {
		log.Fatal("email-stage-fire is restricted to the email staging stack with RESEND_API_URL set to its mail catcher")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	key, from := os.Getenv("KYC_VERIFICATION_RESEND_KEY"), os.Getenv("KYC_VERIFICATION_FROM")
	applicant := "applicant@stage.example"
	run := strconv.FormatInt(time.Now().Unix(), 10)
	failed := 0
	report := func(name string, err error) {
		if err != nil {
			failed++
			log.Printf("%-24s FAILED (%v)", name, err)
			return
		}
		log.Printf("%-24s sent", name)
	}

	report("verification_code", custody.Email{Key: key, From: from}.Send(ctx, applicant, "482913"))
	report("completion", api.SendCompletionEmail(ctx, applicant, "stage-completion-"+run, map[string]string{
		"application_id": "app_stage_" + run, "name": "Stage Applicant", "broker": "Demo Broker",
		"cnic_masked": "*********0001", "cdc_reference": ""}, "broker-mock-default"))
	report("cdc_change_summary", autorepair.Email{Key: key, From: from, To: "owner@stage.example"}.Notify(ctx,
		"pyPSX KYC: CDC page 52 change needs owner", "Page 52: a field moved.\nDecision: owner review (stage test)."))

	// The Studio's event emails: a fake CDC reading on a fake application. Only switched-on emails
	// made in the Studio for these events are sent; with none, nothing is.
	st, err := store.NewPostgres(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("staging KYC database unavailable: %v", err)
	}
	defer st.Close()
	n := eventmail.Notifier{Store: st, Repo: st,
		Contact: func(context.Context, string, string, string) (string, string) { return applicant, "" }}
	disc, _ := json.Marshal([]map[string]string{
		{"section": "Personal details", "field_name": "Father name", "note": "Spelling does not match the CNIC"},
		{"section": "Address", "field_name": "Permanent address", "note": "Upload a utility bill"},
	})
	n.CDCReading(ctx, store.Application{ID: "app_stage_" + run, Tenant: "STAGE", CDCStatus: "Submitted", BrokerName: "Demo Broker", BrokerCode: "broker-mock-default"},
		"Discrepancy Raised", "CDC-STAGE-"+run, disc)
	log.Print("cdc events             announced (sent only for switched-on Studio emails)")
	if failed > 0 {
		log.Fatalf("%d emails failed", failed)
	}
}
