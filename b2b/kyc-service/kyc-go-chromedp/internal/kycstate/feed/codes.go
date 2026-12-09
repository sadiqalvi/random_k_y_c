package feed

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// registrationSends: the sign-up sub-steps after which CDC sent its two codes (P2: page
// 65's Next; P4: page 66's Resend). Opening page 66 or reading its agreement sends none (P5).
var registrationSends = map[string]bool{"start": true, "begin": true, "create": true, "submit_password": true, "password": true, "resend_otp": true, "resend": true}

// RegistrationCodesSentAt is when CDC last sent the two sign-up codes for this
// application's jobs; zero when no job of ours shows it (CDC already held the
// registration: already_done). Until 2026-12-03 any finished sign-up job counted, the
// agreement's read too, which sends nothing.
func RegistrationCodesSentAt(jobs []store.Job) time.Time {
	var at time.Time
	for _, j := range jobs {
		if j.Step != "signup" || j.Status != store.JobCompleted {
			continue
		}
		var p struct {
			SubStep string `json:"sub_step"`
		}
		var r struct {
			Already bool `json:"already_done"`
		}
		_ = json.Unmarshal(j.Payload, &p)
		_ = json.Unmarshal([]byte(j.Result), &r)
		if registrationSends[strings.ToLower(p.SubStep)] && !r.Already && j.UpdatedAt.After(at) {
			at = j.UpdatedAt
		}
	}
	return at
}
