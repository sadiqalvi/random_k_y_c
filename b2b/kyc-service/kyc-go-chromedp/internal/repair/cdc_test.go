package repair

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type toServer struct{ base string }

func (r toServer) RoundTrip(req *http.Request) (*http.Response, error) {
	u, _ := url.Parse(r.base)
	req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(req)
}

func cdcClient(t *testing.T, answer string, seen *string) Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		*seen = string(raw)
		resp, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": answer}}}})
		w.Write(resp)
	}))
	t.Cleanup(srv.Close)
	return Client{Provider: "openrouter", Model: "openrouter/free", Key: "k", HTTP: &http.Client{Transport: toServer{srv.URL}}}
}

func TestAssessCDCAcceptsOnlyNamesFromTheCase(t *testing.T) {
	cases := []CDCCase{
		{ID: "c1", Page: "50", Step: "50.4", Change: "field_removed", Control: "P50_IBAN", Before: &CDCShape{Kind: "text", Required: true, Visible: true}, Unknown: []string{"P50_IBAN_NO"}},
		{ID: "c2", Page: "50", Step: "50.4", Change: "field_added", Control: "P50_IBAN_NO", Missing: []string{"P50_IBAN"}, Rejected: []string{"P50_IBAN"}},
	}
	var seen string
	good := `{"decisions":[{"id":"c1","class":"renamed","replacement":"P50_IBAN_NO"},{"id":"c2","class":"new_field","replacement":""}]}`
	ds, err := cdcClient(t, good, &seen).AssessCDC(context.Background(), cases)
	if err != nil || len(ds) != 2 || ds[0].Replacement != "P50_IBAN_NO" {
		t.Fatalf("good answer: %v %+v", err, ds)
	}
	// The request is the case data and fixed instructions: free-only routing,
	// no data collection, a strict schema.
	if !strings.Contains(seen, `"data_collection":"deny"`) || !strings.Contains(seen, `"strict":true`) || !strings.Contains(seen, "untrusted data") {
		t.Fatalf("request: %s", seen)
	}
	for name, answer := range map[string]string{
		"invented name":   `{"decisions":[{"id":"c1","class":"renamed","replacement":"P50_OTHER"},{"id":"c2","class":"cosmetic","replacement":""}]}`,
		"rejected name":   `{"decisions":[{"id":"c1","class":"removed","replacement":""},{"id":"c2","class":"renamed","replacement":"P50_IBAN"}]}`,
		"name off rename": `{"decisions":[{"id":"c1","class":"removed","replacement":"P50_IBAN_NO"},{"id":"c2","class":"cosmetic","replacement":""}]}`,
		"unknown class":   `{"decisions":[{"id":"c1","class":"approve","replacement":""},{"id":"c2","class":"cosmetic","replacement":""}]}`,
		"missing id":      `{"decisions":[{"id":"c1","class":"removed","replacement":""}]}`,
		"duplicate id":    `{"decisions":[{"id":"c1","class":"removed","replacement":""},{"id":"c1","class":"removed","replacement":""}]}`,
		"extra field":     `{"decisions":[{"id":"c1","class":"removed","replacement":"","note":"x"},{"id":"c2","class":"cosmetic","replacement":""}]}`,
		"not json":        `I think c1 was renamed`,
	} {
		if _, err := cdcClient(t, answer, &seen).AssessCDC(context.Background(), cases); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := (Client{Provider: "openrouter", Model: "openrouter/free", Key: "k"}).AssessCDC(context.Background(), []CDCCase{{ID: "c1", Page: "50", Change: "field_added", Control: "<script>"}}); err == nil {
		t.Fatal("a non-identifier name reached the model")
	}
	if _, err := (Client{Provider: "openrouter", Model: "deepseek/deepseek-chat", Key: "k"}).AssessCDC(context.Background(), cases); err == nil {
		t.Fatal("a paid model was used")
	}
}
