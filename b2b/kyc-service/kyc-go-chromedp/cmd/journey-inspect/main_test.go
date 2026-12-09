package main

import (
	"context"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"testing"
)

func TestInspectionCannotRegisterOrReset(t *testing.T) {
	gate := inspectSession{}
	for _, spec := range []cgp.SubmitSpec{{PageID: "66", Request: "Register"}, {PageID: "94", Request: "Submit"}, {PageID: "66", Request: "OTP"}, {PageID: "50", Request: "BIO_Next"}} {
		if _, e := gate.Submit(context.Background(), spec); e == nil {
			t.Fatal("write allowed", spec.PageID)
		}
	}
}
