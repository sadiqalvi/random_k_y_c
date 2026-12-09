package steps

import (
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Deps are the collaborators every page lane is built from.
type Deps struct {
	Store store.Store
	// Identity owns each applicant's ONE CDC session (browser + login). Every lane
	// that touches the portal as the applicant borrows it through an exclusive
	// lease, so lanes never collide on the same browser and never log in twice.
	Identity *BrowserIdentitySessionProvider
	// Signup owns the un-authenticated registration browser (pages 63-66).
	Signup *BrowserSignupSessionProvider
	// Reset owns the un-authenticated Forgot Password browser (page 94): same
	// kind of window as registration's, kept apart so neither can touch the other.
	Reset *BrowserSignupSessionProvider
	// Provinces caches CGP's city→province answers across applicants.
	Provinces *cgp.ProvinceCache
	// Intermediary is the default CDC intermediary code for registration.
	Intermediary string
}

// Lanes returns one worker lane per CDC portal page, in flow order. Each lane is
// defined next to its page's handler (the …Lane function in each file), so a page
// — its handler, its workers, its timeout — lives in one place:
//
//	signup.go        pages 63 → 65 → 66  registration + OTP
//	password_reset.go page 94            forgot password (codes + new password)
//	account_type.go  pages 1/139 → 113   Sahulat / Normal profile
//	biometric.go     home + page 50.1    CDC Access biometric gate
//	identity.go      page 50             email / mobile / IBAN verification
//	resume.go        home                resume point, discrepancies
//	schema.go        page 52 (+ any)     NADRA autofill, live page schema
//	personal.go      page 52             personal details + address
//	profession.go    page 54.1           profession & income
//	nominee.go       page 54.3           nominee
//	zakat.go         page 54.4           zakat
//	fatca.go         page 55.1           FATCA
//	sdd.go           page 55.2           AML / PEP screening
//	documents.go     pages 67–120        document upload / view / delete
//	review.go        page 90             review modal
//	declaration.go   page 86             final declaration (the real submit)
//	broker_tag.go    page 62             broker tagging
//	submission.go    52 → … → 86 → 62    the whole saved application, one job
//	status.go        home, after submit  30-min weekday status scans
func Lanes(d Deps) []worker.Lane {
	return []worker.Lane{
		SignupLane(d),
		PasswordResetLane(d),
		AccountTypeLane(d),
		BiometricLane(d),
		IdentityLane(d),
		HomeLane(d),
		SchemaLane(d),
		PersonalLane(d),
		ProfessionLane(d),
		NomineeLane(d),
		ZakatLane(d),
		FatcaLane(d),
		SddLane(d),
		DocumentsLane(d),
		ReviewLane(d),
		DeclarationLane(d),
		BrokerTagLane(d),
		SubmissionLane(d),
		StatusLane(d),
	}
}

// formLaneTimeout covers: waiting for the applicant's session lease, a cold login
// if the warm window lapsed (≤ 150s), and the page's own render + submit.
const formLaneTimeout = 4 * time.Minute

// formLane is the common shape of a single-step form page lane.
func formLane(name, page, step string, h worker.Handler) worker.Lane {
	return worker.Lane{
		Name: name, Page: page,
		Handlers:   map[string]worker.Handler{step: h},
		Workers:    1,
		JobTimeout: formLaneTimeout,
	}
}
