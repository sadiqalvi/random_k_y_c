package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

func main() {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", true),
		chromedp.WindowSize(1366, 900),
	)

	allocCtx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancel()

	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	artifactDir := `C:\Users\DELL\.gemini\antigravity-ide\brain\3245df1b-ad9c-4ef6-8411-4cdd0bafa75d`

	var bufWarmup, bufMobileError []byte

	log.Println("1. Navigating to http://localhost:3002 and resetting localStorage...")
	err := chromedp.Run(ctx,
		chromedp.Navigate("http://localhost:3002"),
		chromedp.Sleep(2*time.Second),
		chromex.Evaluate(`localStorage.clear(); sessionStorage.clear();`, nil),
		chromedp.Navigate("http://localhost:3002"),
		chromedp.Sleep(2*time.Second),
	)
	if err != nil {
		log.Fatalf("navigate failed: %v", err)
	}

	log.Println("2. Clicking 'I Already Have an Account' / Resume...")
	err = chromedp.Run(ctx,
		chromedp.Click(`//h3[contains(text(), "I Already Have an Account")]`, chromedp.BySearch),
		chromedp.Sleep(1*time.Second),
		chromedp.SetValue(`input[placeholder="4210100000011"]`, "4210100000011", chromedp.ByQuery),
		chromedp.SetValue(`input[type="password"]`, "TestPass@CDC12", chromedp.ByQuery),
		chromedp.Sleep(500*time.Millisecond),
		chromedp.Click(`//button[contains(text(), "Resume KYC Application")]`, chromedp.BySearch),
		chromedp.Sleep(2*time.Second),
	)
	if err != nil {
		log.Printf("Resume click: %v", err)
	}

	log.Println("3. Inspecting / Capturing Warmup Loading Screen...")
	var warmupHeading string
	_ = chromedp.Run(ctx,
		chromedp.Sleep(1*time.Second),
		chromedp.Text(`h3`, &warmupHeading, chromedp.ByQuery),
		chromedp.FullScreenshot(&bufWarmup, 90),
	)

	log.Printf("Warmup Screenshot buffer size: %d bytes (Heading: %q)", len(bufWarmup), warmupHeading)
	if len(bufWarmup) > 0 {
		_ = os.WriteFile("kyc_warmup_screen.png", bufWarmup, 0644)
		dest := filepath.Join(artifactDir, "kyc_warmup_screen.png")
		if err := os.WriteFile(dest, bufWarmup, 0644); err != nil {
			log.Printf("ERR writing warmup to dest: %v", err)
		} else {
			log.Printf("SUCCESS saved warmup screenshot to %s", dest)
		}
	}

	log.Println("4. Skipping warmup to reach interactive form...")
	_ = chromedp.Run(ctx,
		chromedp.ActionFunc(func(c context.Context) error {
			var hasSkip bool
			_ = chromex.Evaluate(`!!document.querySelector('button[type="button"]') && [...document.querySelectorAll('button')].some(b => b.textContent.includes('Skip waiting'))`, &hasSkip).Do(c)
			if hasSkip {
				log.Println("Clicking 'Skip waiting and proceed with offline form'...")
				return chromedp.Click(`//button[contains(text(), "Skip waiting and proceed with offline form")]`, chromedp.BySearch).Do(c)
			}
			return nil
		}),
		chromedp.Sleep(2*time.Second),
	)

	log.Println("5. Filling Father relative SIM ownership...")
	err = chromedp.Run(ctx,
		chromedp.SetValue(`select`, "Father", chromedp.ByQuery),
		chromedp.Sleep(500*time.Millisecond),
		chromedp.SetValue(`input[placeholder="03XXXXXXXXX"]`, "03001234567", chromedp.ByQuery),
		chromedp.SetValue(`input[placeholder*="13-digit CNIC"]`, "4210111111111", chromedp.ByQuery),
		chromedp.SetValue(`input[placeholder*="printed on relative"]`, "Test Father Name", chromedp.ByQuery),
		chromedp.Click(`#mobile_family_decl`, chromedp.ByID),
		chromedp.Sleep(500*time.Millisecond),
	)
	if err != nil {
		log.Printf("Form filling error: %v", err)
	}

	log.Println("6. Clicking 'Generate OTP'...")
	err = chromedp.Run(ctx,
		chromedp.Click(`//button[contains(text(), "Generate OTP") or contains(text(), "Resend OTP")]`, chromedp.BySearch),
		chromedp.Sleep(4*time.Second),
	)
	if err != nil {
		log.Printf("Generate OTP click: %v", err)
	}

	log.Println("7. Capturing Mobile Card with PTA Verification Error...")
	var errorText string
	_ = chromedp.Run(ctx,
		chromedp.Sleep(2*time.Second),
		chromedp.ActionFunc(func(c context.Context) error {
			_ = chromex.Evaluate(`(function(){
				var el = document.querySelector('[class*="bg-rose-500"]');
				return el ? el.innerText : 'NO_ERROR_FOUND';
			})()`, &errorText).Do(c)
			return nil
		}),
		chromedp.FullScreenshot(&bufMobileError, 90),
	)

	log.Printf("Mobile Error Screenshot buffer size: %d bytes", len(bufMobileError))
	if len(bufMobileError) > 0 {
		_ = os.WriteFile("kyc_relative_sim_error.png", bufMobileError, 0644)
		dest := filepath.Join(artifactDir, "kyc_relative_sim_error.png")
		if err := os.WriteFile(dest, bufMobileError, 0644); err != nil {
			log.Printf("ERR writing mobile error to dest: %v", err)
		} else {
			log.Printf("SUCCESS saved mobile error screenshot to %s", dest)
		}
		fmt.Printf("Detected Error on Front Screen:\n%s\n", errorText)
	}

	log.Println("Done UI Verification!")
}
