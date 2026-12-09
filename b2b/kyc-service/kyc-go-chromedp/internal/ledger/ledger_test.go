package ledger

import (
	"strings"
	"testing"
	"time"
)

func TestAllowedTransitions_Parity(t *testing.T) {
	legal := []struct{ from, to Status }{
		{InProgress, BiometricPending}, {InProgress, Submitted}, {InProgress, Failed},
		{BiometricPending, InProgress}, {BiometricPending, Submitted}, {BiometricPending, Failed},
		{Submitted, Completed}, {Submitted, Rejected}, {Submitted, Failed},
		{Completed, Submitted}, // CDC re-opens an approved profile via a discrepancy
		{Failed, InProgress},   // human reset/retry
	}
	for _, c := range legal {
		if !CanTransition(c.from, c.to) {
			t.Errorf("expected %s -> %s to be legal", c.from, c.to)
		}
	}
	illegal := []struct{ from, to Status }{
		{Rejected, Submitted}, {Rejected, InProgress}, // REJECTED is terminal
		{Completed, Completed}, {Completed, Rejected},
		{InProgress, Completed}, {Submitted, InProgress},
		{Failed, Submitted},
	}
	for _, c := range illegal {
		if CanTransition(c.from, c.to) {
			t.Errorf("expected %s -> %s to be ILLEGAL", c.from, c.to)
		}
	}
}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 12, 0, 0, 0, time.UTC) }

func TestDecideScan_NotBiometricPending(t *testing.T) {
	today := day(2026, 9, 20)
	for _, s := range []Status{InProgress, Submitted, Completed, Rejected, Failed} {
		d := DecideScan(Row{Status: s}, today, MaxScansPerDay)
		if d.Allowed {
			t.Errorf("status %s should not allow a scan", s)
		}
		if !strings.Contains(d.Reason, "not BIOMETRIC_PENDING") {
			t.Errorf("status %s reason = %q", s, d.Reason)
		}
	}
}

func TestDecideScan_FirstScanToday(t *testing.T) {
	today := day(2026, 9, 20)
	d := DecideScan(Row{Status: BiometricPending}, today, MaxScansPerDay)
	if !d.Allowed || d.Reason != "ok" {
		t.Fatalf("first scan should be allowed: %+v", d)
	}
	if d.RemainingToday != MaxScansPerDay-1 {
		t.Fatalf("remaining = %d, want %d", d.RemainingToday, MaxScansPerDay-1)
	}
}

func TestDecideScan_ByDateReset(t *testing.T) {
	today := day(2026, 9, 20)
	yesterday := day(2026, 9, 19)
	// A big count from YESTERDAY must read as 0 today.
	row := Row{Status: BiometricPending, ScansTodayCount: 199, ScansTodayDate: &yesterday}
	d := DecideScan(row, today, MaxScansPerDay)
	if !d.Allowed {
		t.Fatalf("stale (yesterday) counter must reset today: %+v", d)
	}
	if d.RemainingToday != MaxScansPerDay-1 {
		t.Fatalf("remaining = %d, want %d", d.RemainingToday, MaxScansPerDay-1)
	}
}

func TestDecideScan_LimitReached(t *testing.T) {
	today := day(2026, 9, 20)
	row := Row{Status: BiometricPending, ScansTodayCount: MaxScansPerDay, ScansTodayDate: &today}
	d := DecideScan(row, today, MaxScansPerDay)
	if d.Allowed {
		t.Fatal("at the cap, a scan must be refused")
	}
	if !strings.Contains(d.Reason, "daily verification limit reached (200/200)") {
		t.Fatalf("reason = %q", d.Reason)
	}
}

func TestDecideScan_LastAllowedScan(t *testing.T) {
	today := day(2026, 9, 20)
	row := Row{Status: BiometricPending, ScansTodayCount: MaxScansPerDay - 1, ScansTodayDate: &today}
	d := DecideScan(row, today, MaxScansPerDay)
	if !d.Allowed || d.RemainingToday != 0 {
		t.Fatalf("the 200th scan should be allowed with 0 remaining: %+v", d)
	}
}

func TestDecideBackgroundRescan(t *testing.T) {
	now := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	if !DecideBackgroundRescan(nil, now, MinBackgroundRescanIntervalSeconds) {
		t.Fatal("never-scanned should be allowed immediately")
	}
	recent := now.Add(-10 * time.Minute)
	if DecideBackgroundRescan(&recent, now, MinBackgroundRescanIntervalSeconds) {
		t.Fatal("10 min < 30 min floor: should be refused")
	}
	old := now.Add(-31 * time.Minute)
	if !DecideBackgroundRescan(&old, now, MinBackgroundRescanIntervalSeconds) {
		t.Fatal("31 min > 30 min floor: should be allowed")
	}
}
