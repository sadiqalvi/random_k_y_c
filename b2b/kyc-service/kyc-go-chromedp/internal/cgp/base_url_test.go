package cgp

import (
	"strings"
	"testing"
)

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// E20 (owner, 2026-11-27): CDC by default; another address only with both locks
// and only on a local host.
func TestCDCBaseURL_DoubleLock(t *testing.T) {
	ok := []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{}, DefaultBaseURL},
		{map[string]string{EnvAllowFakeCDC: "true"}, DefaultBaseURL}, // the flag alone changes nothing
		{map[string]string{EnvCDCBaseURL: DefaultBaseURL + "/"}, DefaultBaseURL},
		{map[string]string{EnvCDCBaseURL: "http://fake-cdc:8080", EnvAllowFakeCDC: "true"}, "http://fake-cdc:8080"},
		{map[string]string{EnvCDCBaseURL: "http://127.0.0.1:18080/", EnvAllowFakeCDC: "true"}, "http://127.0.0.1:18080"},
		{map[string]string{EnvCDCBaseURL: "http://[::1]:9", EnvAllowFakeCDC: "true"}, "http://[::1]:9"},
		{map[string]string{EnvCDCBaseURL: "http://localhost:9", EnvAllowFakeCDC: "true"}, "http://localhost:9"},
		{map[string]string{EnvCDCBaseURL: "http://cdc.localhost:9", EnvAllowFakeCDC: "true"}, "http://cdc.localhost:9"},
	}
	for _, c := range ok {
		got, err := CDCBaseURL(envOf(c.env))
		if err != nil || got != c.want {
			t.Errorf("%v: got %q, %v; want %q", c.env, got, err, c.want)
		}
	}
	refused := []map[string]string{
		{EnvCDCBaseURL: "http://fake-cdc:8080"},                           // no flag
		{EnvCDCBaseURL: "http://fake-cdc:8080", EnvAllowFakeCDC: "1"},     // only "true" counts
		{EnvCDCBaseURL: "http://fake-cdc:8080", EnvAllowFakeCDC: "TRUE "}, // only lower-case "true"
		{EnvCDCBaseURL: "https://evil.example.com", EnvAllowFakeCDC: "true"},
		{EnvCDCBaseURL: "https://asaanconnect.com", EnvAllowFakeCDC: "true"}, // dotted, even CDC's other name
		{EnvCDCBaseURL: "http://10.0.0.5:8080", EnvAllowFakeCDC: "true"},     // private, not loopback
		{EnvCDCBaseURL: "http://1.1.1.1", EnvAllowFakeCDC: "true"},
		{EnvCDCBaseURL: "http://localhost.evil.com", EnvAllowFakeCDC: "true"},
		{EnvCDCBaseURL: "ftp://fake-cdc", EnvAllowFakeCDC: "true"},
		{EnvCDCBaseURL: "fake-cdc:8080", EnvAllowFakeCDC: "true"},
		{EnvCDCBaseURL: "http://u:p@fake-cdc", EnvAllowFakeCDC: "true"},
		{EnvCDCBaseURL: "http://fake-cdc/cdc", EnvAllowFakeCDC: "true"},
		{EnvCDCBaseURL: "http://fake-cdc/?x=1", EnvAllowFakeCDC: "true"},
		{EnvCDCBaseURL: "http://-bad:1", EnvAllowFakeCDC: "true"},
	}
	for _, env := range refused {
		if got, err := CDCBaseURL(envOf(env)); err == nil {
			t.Errorf("%v: must be refused, got %q", env, got)
		} else if strings.Contains(err.Error(), "p@") {
			t.Errorf("the error must not echo credentials: %v", err)
		}
	}
	e, err := EndpointsFromEnv(envOf(map[string]string{EnvCDCBaseURL: "http://fake-cdc:8080", EnvAllowFakeCDC: "true"}))
	if err != nil || e.BaseURL != "http://fake-cdc:8080" || e.LoginURL() != "http://fake-cdc:8080/cdc/cgp/r/centralized-gateway-portal/login?intermediary="+DefaultEndpoints().Intermediary {
		t.Fatalf("EndpointsFromEnv: %+v %v", e, err)
	}
	if _, err := EndpointsFromEnv(envOf(map[string]string{EnvCDCBaseURL: "http://fake-cdc:8080"})); err == nil {
		t.Fatal("EndpointsFromEnv must refuse a single lock")
	}
	if DefaultEndpoints().BaseURL != DefaultBaseURL || !strings.Contains(DefaultBaseURL, DefaultHost) {
		t.Fatal("the default stays CDC")
	}
}
