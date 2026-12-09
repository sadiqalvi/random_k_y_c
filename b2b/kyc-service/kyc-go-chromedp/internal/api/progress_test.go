package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/custody"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// The admin sees each hosted action and where the applicant is; the trail keeps
// no answers, codes or contact details; the partner view has milestones only.
func TestHostedTrailAndProgressViews(t *testing.T) {
	ctx := context.Background()
	_, st, v := newRetainingServer(t)
	mail := &verificationMail{}
	m := &custody.Manager{Repo: st.(store.ManagedRepository), Key: []byte(strings.Repeat("k", 32)), Mail: mail}
	srv := New(st, stubAuth{}).WithCredentialVault(steps.VaultCredentials{V: v}).WithManaged(m, "https://kyc.example.test")
	h := srv.Router()
	app := createApp(t, h, "good")
	hand := do(t, h, "POST", "/v1/kyc/applications/"+app.ID+"/handoff", `{}`, "good", "s3cret")
	var link struct {
		URL string `json:"url"`
	}
	json.Unmarshal(hand.Body.Bytes(), &link)
	token := strings.Split(link.URL, "#")[1]
	var cookie *http.Cookie
	call := func(action, body string) int {
		t.Helper()
		r := httptest.NewRequest("POST", "/kyc/hosted/"+action, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://kyc.example.test")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if action == "exchange" {
			cookie = rec.Result().Cookies()[0]
		}
		return rec.Code
	}
	if c := call("exchange", `{"token":"`+token+`"}`); c != 200 {
		t.Fatal(c)
	}
	call("state", `{}`) // a read: not in the trail
	call("email", `{"cnic":"`+app.CNIC+`","path":"new","email":"owner@example.test","mobile":"03000000000"}`)
	if c := call("verify", `{"code":"`+mail.code+`","consent":true}`); c != 200 {
		t.Fatal("verify", c)
	}
	call("save_form", `{"section":"personal","group":"details","fields":{"P52_NAME":"secret-answer"}}`)

	a, err := st.GetApplication(ctx, "t1", app.ID)
	if err != nil {
		t.Fatal(err)
	}
	full := srv.adminProgress(ctx, a, nil)
	trail := full["trail"].([]TrailEvent)
	var actions []string
	for _, e := range trail {
		actions = append(actions, e.Action)
	}
	if strings.Join(actions, ",") != "exchange,email,verify,save_form" {
		t.Fatalf("trail %v", actions)
	}
	if trail[3].Detail != "section=personal group=details" {
		t.Fatalf("detail %q", trail[3].Detail)
	}
	raw, _ := json.Marshal(full)
	for _, leak := range []string{"secret-answer", "owner@example.test", "03000000000", mail.code} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("admin progress carries %q", leak)
		}
	}
	if full["email_verified"] != true || full["path"] != "A: new to CDC" {
		t.Fatalf("enrollment %v %v", full["email_verified"], full["path"])
	}
	done := map[string]bool{}
	for _, ms := range full["milestones"].([]Milestone) {
		done[ms.Key] = ms.Done
	}
	if !done["opened"] || !done["email_verified"] || done["submitted"] {
		t.Fatalf("milestones %v", done)
	}

	part := srv.partnerProgress(ctx, a, nil)
	if len(part) != 2 || part["milestones"] == nil || part["waiting_on"] != "CDC account ready (signed in or registered)" {
		t.Fatalf("partner view %v", part)
	}
}
