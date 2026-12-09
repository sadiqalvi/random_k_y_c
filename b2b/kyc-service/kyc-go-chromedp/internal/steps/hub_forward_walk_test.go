package steps

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// Owner, 2026-10-31: the walk presses the hub's "Submit Asset Class" and tells
// the owner when it does anything but open page 62.
func TestClassifyForward(t *testing.T) {
	const p62 = "https://example.test/cdc/cgp/r/centralized-gateway-portal/cgp-asset-class?session=1&cs=x"
	for _, c := range []struct {
		clicked, landed string
		blocked         []string
		want            string
	}{
		{"clicked", p62, nil, ForwardOpened62},
		{"clicked", p62, []string{"page submit"}, ForwardSentRequest},
		{"clicked", "", []string{"POST /cdc/wwv_flow.ajax"}, ForwardSentRequest},
		{"clicked", "https://example.test/cdc/cgp/r/centralized-gateway-portal/home?session=1", nil, ForwardElsewhere},
		{"clicked", "", nil, ForwardNoEffect},
		{"absent", "", nil, ForwardAbsent},
		{"disabled", "", nil, ForwardDisabled}, // #454: told apart from absent
	} {
		got := classifyForward(c.clicked, c.landed, c.blocked)
		if got.Kind != c.want {
			t.Errorf("%s %q %v: got %s, want %s", c.clicked, c.landed, c.blocked, got.Kind, c.want)
		}
	}
	if r := classifyForward("clicked", p62, nil); r.Landed != "cgp-asset-class" {
		t.Errorf("landed route %q", r.Landed)
	}
}

func TestBlockedRequestKeepsNoQuery(t *testing.T) {
	const cdc = "https://example.test"
	form := func(v string) []*network.PostDataEntry {
		return []*network.PostDataEntry{{Bytes: base64.StdEncoding.EncodeToString([]byte(v))}}
	}
	accept := &network.Request{Method: "POST", URL: "https://example.test/cdc/wwv_flow.accept?p_context=x&session=123",
		PostDataEntries: form("p_flow_id=1&p_flow_step_id=56&p_instance=987654321&p_request=Submit&P56_NAME=Someone")}
	if got := blockedRequest(accept, cdc); got != "page submit page=56 request=Submit" {
		t.Errorf("accept: %q", got)
	}
	ajax := &network.Request{Method: "POST", URL: "https://example.test/cdc/wwv_flow.ajax?p_flow_id=1&session=123456",
		PostDataEntries: form("p_flow_step_id=62&p_instance=987654321&p_request=PLUGIN%3DSECRETLONGENCRYPTEDPLUGINID1234567890&x01=Someone")}
	got := blockedRequest(ajax, cdc)
	if got != "POST /cdc/wwv_flow.ajax page=62 request=PLUGIN" {
		t.Errorf("ajax: %q", got)
	}
	for _, leaked := range []string{"123456", "987654321", "Someone", "SECRET"} {
		if strings.Contains(blockedRequest(accept, cdc)+blockedRequest(ajax, cdc), leaked) {
			t.Errorf("%q leaked", leaked)
		}
	}
	process := &network.Request{Method: "POST", URL: "https://example.test/cdc/wwv_flow.ajax", PostDataEntries: form("p_flow_step_id=56&p_request=APPLICATION_PROCESS%3DSET_ASSET")}
	if got := blockedRequest(process, cdc); got != "POST /cdc/wwv_flow.ajax page=56 request=APPLICATION_PROCESS=SET_ASSET" {
		t.Errorf("process: %q", got)
	}
	// 2026-10-31 live: the hub's press also posts an analytics event elsewhere.
	analytics := blockedRequest(&network.Request{Method: "POST", URL: "https://api2.analytics.test/2/httpapi?k=1"}, cdc)
	if analytics != "POST api2.analytics.test/2/httpapi (not CDC)" {
		t.Errorf("analytics: %q", analytics)
	}
	press, opened := pressRefusals([]string{"POST /cdc/wwv_flow.ajax page=56 request=PLUGIN", "POST /cdc/wwv_flow.ajax page=62 request=PLUGIN", "POST /x", analytics})
	if len(press) != 2 || len(opened) != 2 {
		t.Errorf("press %v opened %v", press, opened)
	}
}

func TestForwardAlerts(t *testing.T) {
	if _, _, ok := forwardAlert("form-saved", forwardResult{Kind: ForwardOpened62}, false); ok {
		t.Fatal("the mapped outcome must not email the owner")
	}
	if _, _, ok := forwardAlert("form-saved", forwardResult{Kind: ForwardAbsent}, false); ok {
		t.Fatal("a hub without the button must not email the owner")
	}
	for _, c := range []struct {
		r         forwardResult
		submitted bool
		subject   string
	}{
		{forwardResult{Kind: ForwardOpened62}, true, "submitted form-saved"},
		{forwardResult{Kind: ForwardSentRequest, Blocked: []string{"page submit"}}, false, "now sends a request"},
		{forwardResult{Kind: ForwardElsewhere, Landed: "info"}, false, "opens another page"},
		{forwardResult{Kind: ForwardNoEffect, Messages: []string{"Please upload documents"}}, false, "did nothing"},
	} {
		subject, text, ok := forwardAlert("form-saved", c.r, c.submitted)
		if !ok || !strings.Contains(subject, c.subject) || !strings.Contains(text, "form-saved") {
			t.Errorf("%s: %q", c.r.Kind, subject)
		}
	}
	if _, text, _ := forwardAlert("form-saved", forwardResult{Kind: ForwardOpened62}, true); !strings.Contains(text, "new CNIC") {
		t.Error("a submitted test account must ask the owner for a new CNIC")
	}
}

func TestPreSubmitStageAlert(t *testing.T) {
	for stage, want := range map[string]bool{
		store.StageFormSaved: true, store.StageRegistered: true, store.StageIdentityVerified: true,
		store.StageSubmitted: false, store.StageBrokerDone: false, store.StageUnknown: false,
	} {
		if preSubmitStage(stage) != want {
			t.Errorf("%s: want %v", stage, want)
		}
	}
	subject, text := staleStageAlert("form-saved", store.StageFormSaved)
	if !strings.Contains(subject, "form-saved") || !strings.Contains(text, "new CNIC") {
		t.Errorf("%q", subject)
	}
}

func TestOwnerAlertSender(t *testing.T) {
	var got []string
	SetOwnerAlert(func(_ context.Context, subject, text string) error {
		got = append(got, subject)
		return nil
	})
	defer SetOwnerAlert(nil)
	alertOwner(context.Background(), "s1", "t1")
	if len(got) != 1 || got[0] != "s1" {
		t.Fatalf("sent %v", got)
	}
	SetOwnerAlert(nil)
	alertOwner(context.Background(), "s2", "t2") // logged only, no panic
}

func TestForwardPressNeedsReadOnlySession(t *testing.T) {
	s := &liveBrowserSession{}
	if _, err := s.pressForwardReadOnly(context.Background(), "https://example.test/", "Submit Asset Class"); err == nil {
		t.Fatal("the press must refuse a session that can write")
	}
}
