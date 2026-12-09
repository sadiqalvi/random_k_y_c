package steps

import (
	"testing"
	"time"
)

// Retries never land in DeepSeek's peak hours (weekdays 01-04 and 06-10 UTC,
// 06-09 and 11-15 in Karachi): owner, 2026-11-12.
func TestWalkRetryTimesAvoidDeepSeekPeak(t *testing.T) {
	pkt := time.FixedZone("Asia/Karachi", 5*3600)
	for _, c := range []struct {
		at    time.Time
		after time.Duration
		want  string
	}{
		{time.Date(2026, 11, 12, 4, 0, 0, 0, pkt), portalRetryAfter, "04:30"},  // off-peak: 30 minutes later
		{time.Date(2026, 11, 12, 5, 45, 0, 0, pkt), portalRetryAfter, "09:00"}, // 06:15 is peak: wait until 09:00
		{time.Date(2026, 11, 12, 8, 0, 0, 0, pkt), accountRetryAfter, "15:00"}, // 12:00 is peak: wait until 15:00
		{time.Date(2026, 11, 14, 8, 0, 0, 0, pkt), accountRetryAfter, "12:00"}, // Saturday: no peak
	} {
		if got := offPeak(c.at.Add(c.after)).In(pkt).Format("15:04"); got != c.want {
			t.Errorf("%s + %s = %s, want %s", c.at.Format("Mon 15:04"), c.after, got, c.want)
		}
	}
}
