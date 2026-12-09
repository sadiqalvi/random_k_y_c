package steps

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/jackc/pgx/v5"
	"github.com/pypsx/kyc-go-chromedp/internal/browser"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/reference"
)

// Explicit local read-only probe. It fills fields in an isolated public browser,
// never calls Submit/Next, requests codes, generates passwords or creates users.
func TestLiveSignupPrefillReadOnly(t *testing.T) {
	if os.Getenv("KYC_LIVE_PREPARE_TEST") != "true" {
		t.Skip("explicit read-only live probe required")
	}
	dsn := os.Getenv("KYC_LIVE_PREPARE_DATABASE_URL")
	if !strings.Contains(dsn, "127.0.0.1:55432/kyc_local?") {
		t.Fatal("probe requires the laptop KYC database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	conn, e := pgx.Connect(ctx, dsn)
	if e != nil {
		t.Fatal("local database unavailable")
	}
	defer conn.Close(context.Background())
	tx, e := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if e != nil {
		t.Fatal("read-only transaction unavailable")
	}
	defer tx.Rollback(context.Background())
	var sc cgp.SignupContext
	var broker string
	e = tx.QueryRow(ctx, `SELECT a.cnic,a.broker_code,j.payload->>'email',j.payload->>'mobile' FROM kyc_applications a JOIN LATERAL (SELECT payload FROM kyc_jobs WHERE application_id=a.id AND payload->>'sub_step' IN ('submit_identity','start') AND payload->>'email' IS NOT NULL ORDER BY created_at DESC LIMIT 1) j ON true WHERE a.id=$1`, os.Getenv("KYC_LIVE_PREPARE_APP_ID")).Scan(&sc.CNIC, &broker, &sc.Email, &sc.Mobile)
	if e != nil || sc.Email == "" || sc.Mobile == "" {
		t.Fatal("local test contact not available")
	}
	mapping, ok := reference.BrokerByCode(broker)
	if !ok {
		t.Fatal("test broker not configured")
	}
	sc.IntermediaryCode = mapping.IntermediaryID
	pool := browser.NewPool(1, browser.Config{Headless: true})
	defer pool.Close()
	started := time.Now()
	tab, e := pool.Acquire(ctx, "read-only-prefill-timing", 2*time.Minute)
	if e != nil {
		t.Fatal("browser unavailable")
	}
	defer tab.Release()
	var accepts atomic.Int32
	chromedp.ListenTarget(tab.Ctx, func(ev any) {
		if r, ok := ev.(*network.EventRequestWillBeSent); ok && r.Request.Method == "POST" && strings.Contains(r.Request.URL, "wwv_flow.accept") {
			accepts.Add(1)
		}
	})
	s := newLiveSession(tab.Ctx, cgp.DefaultEndpoints().BaseURL)
	if e = s.PrepareSignupIdentity(ctx, sc); e != nil {
		t.Fatal("read-only portal preparation failed")
	}
	elapsed := time.Since(started)
	if accepts.Load() != 0 {
		t.Fatal("read-only preparation attempted a CDC submit")
	}
	result := map[string]any{"observed_at": time.Now().UTC(), "live_prepare_ms": elapsed.Milliseconds(), "cdc_accept_posts": accepts.Load(), "scope": "read_only_field_preparation", "cdc_otp_send_measured": false}
	if path := os.Getenv("KYC_LIVE_PREPARE_RESULT_FILE"); path != "" {
		b, _ := json.Marshal(result)
		if e = os.WriteFile(path, b, 0600); e != nil {
			t.Fatal("could not save timing metadata")
		}
	}
	t.Logf("live_prepare_ms=%d cdc_accept_posts=%d (no OTP send measured)", elapsed.Milliseconds(), accepts.Load())
}
