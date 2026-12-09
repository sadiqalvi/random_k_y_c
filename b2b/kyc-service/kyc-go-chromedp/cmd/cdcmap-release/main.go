// Command cdcmap-release proves and activates the CDC map shipped with this
// binary (owner, 2026-10-28; AUTONOMOUS_REPAIR_PLAN.md 3.6-3.7).
//
// Proof: for every page with an open CDC change on the active map, CDC's latest
// recorded reading of that page (kyc_cdc_observations, structure only) must show
// no difference against the new map (cdcmap.Detect). Then ActivateCDCMap swaps
// the release, resolves those changes and resumes the held jobs, all at once.
//
// With -changed (2026-10-30), for a reviewed map change with no open CDC
// change: every page the candidate changes is proven instead. A page with a
// recorded reading must match it; a page with none may only add
// (cdcmap.AdditiveOnly: fields, views, an address where none was recorded) and
// is listed. Anything else is refused.
//
// It never contacts CDC and never runs without -activate (dry run by default).
//
//	DATABASE_URL=... go run ./cmd/cdcmap-release            # show what would happen
//	DATABASE_URL=... go run ./cmd/cdcmap-release -activate  # prove and release
//	DATABASE_URL=... go run ./cmd/cdcmap-release -changed [-activate]
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"reflect"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

func main() {
	activate := flag.Bool("activate", false, "prove and activate (without it, only report)")
	changedMode := flag.Bool("changed", false, "prove every page the candidate changes (a reviewed map change with no open CDC change)")
	flag.Parse()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		log.Fatal("DATABASE_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// F28: no migrations here (they locked tables against the live worker); kyc-api
	// migrates. The seed of this binary's map version is DML and stays.
	pg, err := store.OpenPostgres(ctx, dsn)
	if err != nil {
		log.Fatal(err)
	}
	if err := pg.SeedCDCMaps(ctx); err != nil {
		log.Fatal(err)
	}
	defer pg.Close()
	db := pg.Pool()

	candidate := cdcmap.Baseline()
	var active string
	if err := db.QueryRow(ctx, `SELECT active_version FROM kyc_cdc_release WHERE singleton`).Scan(&active); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("active map:    %.12s\ncandidate map: %.12s\n", active, candidate.Version())
	if active == candidate.Version() {
		fmt.Println("nothing to release: the candidate is already active")
		return
	}

	rows, err := db.Query(ctx, `SELECT DISTINCT page FROM kyc_cdc_changes WHERE map_version=$1 AND resolved_at IS NULL`, active)
	if err != nil {
		log.Fatal(err)
	}
	var pages []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			log.Fatal(err)
		}
		pages = append(pages, p)
	}
	rows.Close()
	fmt.Printf("pages with open changes: %v\n", pages)

	old, err := pg.LoadCDCMap(ctx, active)
	if err != nil {
		log.Fatal(err)
	}
	// -changed: the pages the candidate changes. One with no recorded reading
	// may only add; the rest are proven on their latest reading below.
	if *changedMode && len(pages) == 0 {
		for _, id := range candidate.PageIDs() {
			after, _ := candidate.Page(id)
			before, ok := old.Page(id)
			if ok && reflect.DeepEqual(before, after) {
				continue
			}
			var n int
			if err := db.QueryRow(ctx, `SELECT count(*) FROM kyc_cdc_observations WHERE page=$1 AND evidence ? 'buttons'`, id).Scan(&n); err != nil {
				log.Fatal(err)
			}
			if n > 0 {
				pages = append(pages, id)
				continue
			}
			if !ok || !cdcmap.AdditiveOnly(before, after) {
				log.Fatalf("page %s changes and has no recorded CDC reading: not released", id)
			}
			fmt.Printf("page %s: only adds (no recorded reading to compare)\n", id)
		}
		fmt.Printf("changed pages proven on their latest reading: %v\n", pages)
	}
	// The reading names the button the old map expected. The proof asks whether
	// CDC's page has the button the candidate expects for that same action.
	translate := func(page, request string, s *cdcmap.Snapshot) string {
		before, ok := old.Page(page)
		after, ok2 := s.Page(page)
		if !ok || !ok2 || request == "" {
			return request
		}
		for key, a := range before.Actions {
			if a.Request == request {
				if b, ok := after.Actions[key]; ok {
					return b.Request
				}
			}
		}
		return request
	}
	verify := func(ctx context.Context, s *cdcmap.Snapshot) error {
		if len(pages) == 0 {
			return errors.New("no open CDC change to prove against; nothing is released without evidence")
		}
		for _, page := range pages {
			var raw []byte
			if err := db.QueryRow(ctx, `SELECT evidence FROM kyc_cdc_observations WHERE page=$1 AND evidence ? 'buttons' ORDER BY observed_at DESC LIMIT 1`, page).Scan(&raw); err != nil {
				return fmt.Errorf("page %s: no recorded CDC reading with its buttons: %w", page, err)
			}
			var o cdcmap.Observation
			if err := json.Unmarshal(raw, &o); err != nil {
				return fmt.Errorf("page %s: %w", page, err)
			}
			o.Version = s.Version() // the reading is structure only; compare it with the candidate
			o.ExpectedRequest = translate(page, o.ExpectedRequest, s)
			changes, err := cdcmap.Detect(s, o)
			if err != nil {
				return fmt.Errorf("page %s: %w", page, err)
			}
			if len(changes) > 0 {
				return fmt.Errorf("page %s: CDC's latest reading still differs from the candidate: %+v", page, changes)
			}
			fmt.Printf("page %s: CDC's latest reading matches the candidate\n", page)
		}
		return nil
	}
	if !*activate {
		if err := verify(ctx, candidate); err != nil {
			fmt.Println("proof fails:", err)
			os.Exit(1)
		}
		fmt.Println("proof passes; run again with -activate to release")
		return
	}
	if err := pg.SaveProvenCDCMap(ctx, candidate, verify); err != nil {
		log.Fatal("not proven: ", err)
	}
	if err := pg.ActivateCDCMap(ctx, active, candidate.Version()); err != nil {
		log.Fatal("activate: ", err)
	}
	fmt.Println("released: held jobs on the proven pages resume")
}
