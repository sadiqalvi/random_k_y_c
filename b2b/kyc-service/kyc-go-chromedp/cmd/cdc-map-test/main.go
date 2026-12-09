// Command cdc-map-test reads every page of the CDC map on the test accounts and
// writes what it found, page by page (owner, 2026-11-07: "test everything, every
// page, of the map so that we can see it"). Read only: every send is refused in the
// browser. It needs no database and changes no map.
//
//	go run ./cmd/cdc-map-test -ids testdata/repair-ids.local.json -fresh testdata/journey-ids.local.json -out report.md
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/ratelimit"
	"github.com/pypsx/kyc-go-chromedp/internal/steps"
)

func accounts(path string) ([]steps.MapTestAccount, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("test accounts file unavailable")
	}
	var f struct {
		IDs []struct {
			CNIC, Password, Label string
		} `json:"test_ids"`
	}
	if json.Unmarshal(raw, &f) != nil || len(f.IDs) == 0 {
		return nil, errors.New("invalid test accounts file")
	}
	out := make([]steps.MapTestAccount, 0, len(f.IDs))
	for _, id := range f.IDs {
		out = append(out, steps.MapTestAccount{CNIC: id.CNIC, Password: id.Password, Label: id.Label})
	}
	return out, nil
}

// fresh reads the entry marked "new" of a journey-ids file, with its first email.
func fresh(path string) (*steps.MapTestFresh, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("fresh account file unavailable")
	}
	var f struct {
		IDs []struct {
			CNIC, Kind string
		} `json:"test_ids"`
		Emails []string `json:"emails"`
		Mobile string   `json:"mobile"`
	}
	if json.Unmarshal(raw, &f) != nil || len(f.Emails) == 0 || f.Mobile == "" {
		return nil, errors.New("invalid fresh account file")
	}
	for _, id := range f.IDs {
		if id.Kind == "new" {
			return &steps.MapTestFresh{CNIC: id.CNIC, Email: f.Emails[0], Mobile: f.Mobile}, nil
		}
	}
	return nil, errors.New("no fresh account in the file")
}

func main() {
	ids := flag.String("ids", "testdata/repair-ids.local.json", "test accounts")
	freshFile := flag.String("fresh", "", "file with a fresh CNIC, to read pages 65 and 66")
	out := flag.String("out", "", "write the report here (Markdown; a .json beside it)")
	only := flag.String("only", "", "comma-separated labels to read, default all")
	flag.Parse()
	// Browser diagnostics may hold session addresses; the report does not.
	if os.Getenv("MAP_TEST_LOG") == "" {
		log.SetOutput(io.Discard)
	}
	list, err := accounts(*ids)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if *only != "" {
		want := map[string]bool{}
		for _, l := range strings.Split(*only, ",") {
			want[strings.TrimSpace(l)] = true
		}
		var kept []steps.MapTestAccount
		for _, a := range list {
			if want[a.Label] {
				kept = append(kept, a)
			}
		}
		list = kept
	}
	var f *steps.MapTestFresh
	if *freshFile != "" {
		if f, err = fresh(*freshFile); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	pool := browser.NewPool(1, browser.Config{Headless: true, UserAgent: os.Getenv("CGP_UA")})
	defer pool.Close()
	pace := steps.LimiterPacer(ratelimit.NewMemory(), []ratelimit.Bucket{{Key: "map-test", RatePerMin: 20, Burst: 1}})
	report := steps.RunMapTest(ctx, steps.RuntimeConfig{Pool: pool, Endpoints: cgp.DefaultEndpoints(), Pace: pace}, list, f)
	text := report.Markdown()
	if *out == "" {
		fmt.Print(text)
		return
	}
	if err := os.WriteFile(*out, []byte(text), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	raw, _ := json.MarshalIndent(report, "", " ")
	_ = os.WriteFile(strings.TrimSuffix(*out, ".md")+".json", raw, 0o600)
	fmt.Println("written", *out)
}
