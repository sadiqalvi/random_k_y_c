package proxy

import "testing"

func TestPool_StablePerSession(t *testing.T) {
	p := NewPool([]string{"http://a", "http://b", "http://c"})
	first := p.For("cnic-1")
	for i := 0; i < 5; i++ {
		if got := p.For("cnic-1"); got != first {
			t.Fatalf("session egress changed mid-flow: %q != %q", got, first)
		}
	}
}

func TestPool_SpreadsAcrossSessions(t *testing.T) {
	p := NewPool([]string{"http://a", "http://b", "http://c"})
	seen := map[string]bool{}
	for _, k := range []string{"s1", "s2", "s3"} {
		seen[p.For(k)] = true
	}
	if len(seen) < 2 {
		t.Fatalf("expected sessions spread over multiple egresses, got %v", seen)
	}
}

func TestPool_EmptyMeansDirect(t *testing.T) {
	p := NewPool(nil)
	if !p.Empty() {
		t.Fatal("nil proxies => Empty")
	}
	if p.For("x") != "" {
		t.Fatal("empty pool => direct egress (\"\")")
	}
}

func TestPool_ReleaseAllowsReassignment(t *testing.T) {
	p := NewPool([]string{"http://a", "http://b"})
	a := p.For("s1")
	p.Release("s1")
	// After release the key is forgotten; a fresh assignment is valid (may differ).
	if _, ok := p.assigned["s1"]; ok {
		t.Fatal("release should forget the assignment")
	}
	_ = a
}
