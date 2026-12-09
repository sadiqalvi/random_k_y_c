// Package ledger ports the CGP onboarding ledger's PURE decision logic from
// services/onboarding_worker/ledger.py: legal status transitions, the per-day
// scan throttle, and the background-rescan cadence. The Postgres repository and
// the "increment the count BEFORE a browser boots" write live in the worker
// layer (Phase G+); this package is the deterministic core, unit-testable
// without a DB, and kept in parity with the Python via ledger_test.go.
package ledger

import "time"

// Status is an application's lifecycle state (port of ledger.Status).
type Status string

const (
	InProgress       Status = "IN_PROGRESS"
	BiometricPending Status = "BIOMETRIC_PENDING"
	Submitted        Status = "SUBMITTED"
	Completed        Status = "COMPLETED"
	Rejected         Status = "REJECTED"
	Failed           Status = "FAILED"
)

// AllowedTransitions is the legal status graph. Anything not listed is a caller
// bug. Mirrors ledger.ALLOWED_TRANSITIONS exactly, including:
//   - BIOMETRIC_PENDING -> IN_PROGRESS (resume a parked app)
//   - COMPLETED -> SUBMITTED (CDC re-opens an approved profile via a discrepancy)
//   - REJECTED is terminal; FAILED -> IN_PROGRESS (human reset/retry)
var AllowedTransitions = map[Status]map[Status]bool{
	InProgress:       {BiometricPending: true, Submitted: true, Failed: true},
	BiometricPending: {InProgress: true, Submitted: true, Failed: true},
	Submitted:        {Completed: true, Rejected: true, Failed: true},
	Completed:        {Submitted: true},
	Rejected:         {},
	Failed:           {InProgress: true},
}

// MaxScansPerDay is the runaway-loop guard for the biometric poll (not a product
// limit; set well above honest usage). Mirrors ledger.MAX_SCANS_PER_DAY.
const MaxScansPerDay = 200

// CanTransition reports whether current -> target is legal.
func CanTransition(current, target Status) bool {
	return AllowedTransitions[current][target]
}

// Row is the subset of a ledger row the decision logic needs (port of LedgerRow).
type Row struct {
	ApplicationID   string
	Status          Status
	ScansTodayCount int
	ScansTodayDate  *time.Time // nil = no counter yet
	// Resume context (carried for fidelity; not used by DecideScan):
	CurrentPage    string
	AccountType    string // "ASN" | "NOR"
	CGPUsername    string // CNIC digits
	HasCGPPassword bool
	CDCTranID      string
}

// ScansUsedToday returns the stored count only if it is for `today` — the
// by-date reset (a stale counter from a previous day reads as 0).
func (r Row) ScansUsedToday(today time.Time) int {
	if r.ScansTodayDate == nil || !sameDay(*r.ScansTodayDate, today) {
		return 0
	}
	return r.ScansTodayCount
}

// ScanDecision is the pure throttle result (port of ledger.ScanDecision).
type ScanDecision struct {
	Allowed        bool
	Reason         string
	RemainingToday int
}

// DecideScan is the pure throttle guard, run BEFORE any browser is allowed to
// boot. A scan is only needed while BIOMETRIC_PENDING, and only up to
// maxPerDay times per calendar day. Reason strings mirror the Python for parity.
func DecideScan(row Row, today time.Time, maxPerDay int) ScanDecision {
	if row.Status != BiometricPending {
		return ScanDecision{
			Allowed: false,
			Reason:  "no scan needed: application is " + string(row.Status) + ", not BIOMETRIC_PENDING",
		}
	}
	used := row.ScansUsedToday(today)
	if used >= maxPerDay {
		return ScanDecision{
			Allowed:        false,
			Reason:         "daily verification limit reached (" + itoa(used) + "/" + itoa(maxPerDay) + "); try tomorrow",
			RemainingToday: 0,
		}
	}
	return ScanDecision{Allowed: true, Reason: "ok", RemainingToday: maxPerDay - used - 1}
}

// MinBackgroundRescanIntervalSeconds is the floor between background (user-absent)
// re-scans of a submitted application (product decision: ~30 min). Mirrors
// ledger.MIN_BACKGROUND_RESCAN_INTERVAL_SECONDS default.
const MinBackgroundRescanIntervalSeconds = 1800

// DecideBackgroundRescan reports whether a background re-scan may run: only once
// at least minIntervalSeconds have elapsed since lastScanAt (nil = never scanned
// = allowed immediately). Clock-injected for testability.
func DecideBackgroundRescan(lastScanAt *time.Time, now time.Time, minIntervalSeconds int) bool {
	if lastScanAt == nil {
		return true
	}
	return now.Sub(*lastScanAt).Seconds() >= float64(minIntervalSeconds)
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
