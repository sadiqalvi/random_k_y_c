package steps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/chromex"
)

type preparedSignup struct {
	URL, FieldsHash, FormHash string
	At                        time.Time
}

// Fingerprint the protected form in memory only. A changed APEX token/document
// must take the original fresh-render path, never reuse a consumed token (R3).
const signupFormFingerprintJS = `(()=>{if(!location.pathname.endsWith('/signup-1')||!window.apex||typeof apex.submit!=='function')return '';const ids=['P63_USER','P63_EMAIL','P63_MOBILE'];if(ids.some(id=>!document.getElementById(id)))return '';const hidden=[...document.querySelectorAll('input[type="hidden"]')].map(e=>[e.name||e.id,e.value]);if(!hidden.length)return '';return JSON.stringify([location.href,hidden])})()`

func signupFieldsHash(items map[string]string) string {
	b, _ := json.Marshal(items)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func (s *liveBrowserSession) PrepareSignupIdentity(caller context.Context, sc cgp.SignupContext) error {
	ctx, done := s.op(caller, opGetTimeout)
	defer done()
	if e := s.lock(ctx); e != nil {
		return e
	}
	defer s.unlock()
	s.preparedSignup = nil
	target := s.abs(cgp.SignupWarmURL(sc.IntermediaryCode))
	var fingerprint string
	_ = chromedp.Run(ctx, chromex.Evaluate(signupFormFingerprintJS, &fingerprint))
	if fingerprint == "" {
		if e := s.navigate(ctx, target); e != nil {
			return e
		}
	}
	items := map[string]string{"P63_USER": sc.CNIC, "P63_EMAIL": sc.Email, "P63_MOBILE": sc.Mobile}
	raw, _ := json.Marshal(items)
	// Quiet DOM assignment only: no input/change/blur event, APEX dynamic action,
	// form submit or OTP send from this preparation helper. The background
	// registration job separately authorizes submission through its durable grant.
	script := fmt.Sprintf(`(()=>{const items=%s;for(const id of Object.keys(items)){const e=document.getElementById(id);if(!e||e.disabled||e.readOnly)return false}for(const [id,value]of Object.entries(items))Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(document.getElementById(id),value);return true})()`, raw)
	var filled bool
	if e := chromedp.Run(ctx, chromex.Evaluate(script, &filled), chromex.Evaluate(signupFormFingerprintJS, &fingerprint)); e != nil {
		return e
	}
	if !filled || fingerprint == "" {
		return fmt.Errorf("CDC signup form changed; safe preparation unavailable")
	}
	h := sha256.Sum256([]byte(fingerprint))
	s.preparedSignup = &preparedSignup{URL: target, FieldsHash: signupFieldsHash(items), FormHash: hex.EncodeToString(h[:]), At: time.Now()}
	return nil
}

// Called under opLock by verified commands or the scoped background start. The
// capability is consumed before any submit, even on failure. All other pages
// retain R3's fresh render. No retry, timeout, lease or portal pacing is removed.
func (s *liveBrowserSession) consumePreparedSignup(ctx context.Context, spec cgp.SubmitSpec) bool {
	prepared := s.preparedSignup
	s.preparedSignup = nil
	if prepared == nil || spec.PageID != "63" || spec.Request != "Next" || spec.SkipNavigate || time.Since(prepared.At) > 10*time.Minute || prepared.URL != s.abs(spec.URL) || prepared.FieldsHash != signupFieldsHash(spec.Items) {
		return false
	}
	var fingerprint string
	if e := chromedp.Run(ctx, chromex.Evaluate(signupFormFingerprintJS, &fingerprint)); e != nil || fingerprint == "" {
		return false
	}
	h := sha256.Sum256([]byte(fingerprint))
	if prepared.FormHash != hex.EncodeToString(h[:]) {
		return false
	}
	return strings.HasPrefix(prepared.URL, s.base)
}
