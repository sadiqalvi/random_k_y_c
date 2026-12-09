// Command fake-cdc serves internal/fakecdc: a stand-in for CDC's portal for the
// rehearsal only (docs/kyc-overhaul/fake-cdc.md). It runs inside the sealed
// rehearsal network; a production worker cannot be pointed at it
// (cgp.CDCBaseURL's two locks).
//
//	go run ./cmd/fake-cdc -addr 127.0.0.1:18080
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/fakecdc"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18080", "listen address (the rehearsal uses :8080 inside its network)")
	anyCode := flag.Bool("accept-any-code", false, "any digits pass as CDC's email and SMS codes once one was sent (laptop testing; never the rehearsal)")
	anyDate := flag.Bool("accept-any-date", false, "any real date of issue passes CDC's step 1 for a CNIC with no scenario date (laptop testing; never the rehearsal)")
	flag.Parse()
	fake := fakecdc.New(nil)
	fake.AcceptAnyCode = *anyCode
	fake.AcceptAnyDate = *anyDate
	srv := &http.Server{Addr: *addr, Handler: fake, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("fake-cdc: listening on %s (NOT CDC: a rehearsal stand-in)", *addr)
	if *anyCode {
		log.Printf("fake-cdc: any digits pass as CDC's email and SMS codes (-accept-any-code)")
	}
	if *anyDate {
		log.Printf("fake-cdc: any real date of issue passes (-accept-any-date)")
	}
	log.Fatal(srv.ListenAndServe())
}
