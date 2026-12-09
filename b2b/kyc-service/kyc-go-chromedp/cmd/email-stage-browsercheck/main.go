// Command email-stage-browsercheck verifies only the isolated localhost email UI.
package main

import (
	"context"
	"fmt"
	"github.com/chromedp/chromedp"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	if len(os.Args) != 2 {
		panic("supply staging directory")
	}
	root := os.Args[1]
	raw, err := os.ReadFile(filepath.Join(root, ".runtime", "seed.env"))
	if err != nil {
		panic("staging credentials unavailable")
	}
	env := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			env[k] = v
		}
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(`C:\Program Files\Google\Chrome\Application\chrome.exe`), chromedp.Flag("ignore-certificate-errors", true), chromedp.WindowSize(1440, 1000))
	alloc, done := chromedp.NewExecAllocator(context.Background(), opts...)
	defer done()
	ctx, cancel := chromedp.NewContext(alloc)
	defer cancel()
	ctx, timeout := context.WithTimeout(ctx, 90*time.Second)
	defer timeout()
	if err = chromedp.Run(ctx, chromedp.Navigate("https://localhost:18443/login"), chromedp.WaitVisible("#email"), chromedp.SendKeys("#email", env["STAGE_ADMIN_EMAIL"]), chromedp.SendKeys("#pw", env["STAGE_ADMIN_PASSWORD"]), chromedp.Click(`button[type="submit"]`), chromedp.WaitVisible(`a[href="/email-studio"]`), chromedp.Click(`a[href="/email-studio"]`), chromedp.Poll(`(()=>{let d=document.querySelector('iframe[title="Broker API Email Studio"]')?.contentDocument;return !!(d&&d.querySelector('#template')?.options.length===29&&d.querySelector('#preview')?.srcdoc.length>100)})()`, nil, chromedp.WithPollingTimeout(40*time.Second))); err != nil {
		panic(fmt.Sprintf("stage browser check: %v", err))
	}
	// srcdoc assignment precedes frame paint; allow a paint before capturing each layout.
	var desktop, phone []byte
	if err = chromedp.Run(ctx, chromedp.Sleep(time.Second), chromedp.FullScreenshot(&desktop, 85), chromedp.Evaluate(`document.querySelector('iframe[title="Broker API Email Studio"]').contentDocument.querySelector('button[data-device="phone"]').click()`, nil), chromedp.Sleep(time.Second), chromedp.FullScreenshot(&phone, 85)); err != nil {
		panic(err)
	}
	dir := filepath.Join(root, "results")
	os.MkdirAll(dir, 0700)
	os.WriteFile(filepath.Join(dir, "desktop.png"), desktop, 0600)
	os.WriteFile(filepath.Join(dir, "phone.png"), phone, 0600)
	fmt.Println("PASS: prescribed login, admin navigation, 29-template embedded editor and rendered preview; desktop/phone screenshots saved")
}
