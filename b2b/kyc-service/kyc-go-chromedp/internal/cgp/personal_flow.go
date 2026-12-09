package cgp

import (
	"context"
	"net/url"
	"strings"
	"sync"
)

// PersonalFlow drives CGP page 52 over a Session (port of flow/personal.PersonalFlow).
type PersonalFlow struct {
	S Session
	// ProvinceCache remembers a city's derived province code for this process. A
	// city's province never changes, so this avoids a fresh page render per
	// keystroke-draft; an empty cache simply means asking CDC again. Optional —
	// nil disables caching. Concurrency-safe.
	ProvinceCache *ProvinceCache
}

// personalURL builds page 52's URL for a sub-step.
func personalURL(cnic, instance, step string) string {
	q := url.Values{}
	q.Set("p52_uin", cnic)
	q.Set("p52_current_step", step)
	q.Set("session", instance)
	return PersonalPage + "?" + q.Encode()
}

// FetchAksa renders page 52 and extracts NADRA's reference data (read-only).
func (f PersonalFlow) FetchAksa(ctx context.Context, cnic, instance string) (AksaProfile, error) {
	body, err := mappedGet(ctx, f.S, personalURL(cnic, instance, "1"))
	if err != nil {
		return AksaProfile{}, err
	}
	return ParseAksa(body), nil
}

// FetchPersonalPrefill reads the whole identity sub-step as CGP rendered it (read-only).
func (f PersonalFlow) FetchPersonalPrefill(ctx context.Context, cnic, instance string) (PersonalPrefill, error) {
	body, err := mappedGet(ctx, f.S, personalURL(cnic, instance, "1"))
	if err != nil {
		return PersonalPrefill{}, err
	}
	return ParsePersonalPrefill(body), nil
}

// SubmitPersonalDetails submits page 52 sub-step 1 (identity) with Next_Personal.
func (f PersonalFlow) SubmitPersonalDetails(ctx context.Context, cnic, instance string, a PersonalDetailsAnswers) (SubmitResult, error) {
	target := AdvanceURL("", PersonalPage, "p52", cnic, instance, "1")
	return mappedSubmit(ctx, f.S, SubmitSpec{
		URL: target, PageID: "52", Request: "Next_Personal",
		Items: PersonalItems(a), ExpectRedirect: true,
	})
}

// SubmitAddress submits page 52 sub-step 2 (contact & address) with Proceed_mobile.
// It resolves any missing province codes from the city via CGP's own Dynamic
// Action (never a local city->province table), and sends P52_CURRENT_STEP=2 like
// the real browser does.
func (f PersonalFlow) SubmitAddress(ctx context.Context, cnic, instance string, a AddressAnswers) (SubmitResult, error) {
	target := AdvanceURL("", PersonalPage, "p52", cnic, instance, "2")
	items := AddressItems(a)
	items["P52_CURRENT_STEP"] = "2"
	if items["P52_PERMANENT_PROVINCE_CODE"] == "" || items["P52_CURRENT_MAILING_PROVINCE_CODE"] == "" {
		derived := f.ResolveProvinces(ctx, target, items["P52_PERMANENT_CITY"], items["P52_CURRENT_MAILING_CITY"])
		for k, v := range derived {
			items[k] = v
		}
	}
	spec := SubmitSpec{
		URL: target, PageID: "52", Request: "Proceed_mobile",
		Items: items, ExpectRedirect: true,
		FireChangeFor: []string{"P52_CURRENT_STEP"},
	}
	// A city sent whose province CDC did not give above: the city is set on the
	// submit page as a person's browser sets it, with its change, and the submit
	// waits for CDC's action to fill the province from it. Before, the city was set
	// quietly and no province went: on a new CDC profile (nothing saved to keep)
	// CDC refused with "Mailing Address Province must be filled" (2026-12-09,
	// application b4931fa1). Only then: a known province is sent as before.
	spec.FireChangeFor = append(spec.FireChangeFor, CitiesWithoutProvince(items)...)
	spec.AwaitChangeRequests = len(spec.FireChangeFor) > 1
	return mappedSubmit(ctx, f.S, spec)
}

// CitiesWithoutProvince names the city items in items whose province code is
// not there, in a fixed order.
func CitiesWithoutProvince(items map[string]string) []string {
	var out []string
	for _, city := range []string{"P52_PERMANENT_CITY", "P52_CURRENT_MAILING_CITY"} {
		if strings.TrimSpace(items[city]) != "" && strings.TrimSpace(items[provinceFromCity[city]]) == "" {
			out = append(out, city)
		}
	}
	return out
}

// ResolveProvinces asks CGP for each city's province code — its answer, not ours.
// There is deliberately no local city->province table (405 cities; the mapping
// lives only inside CDC and a stale copy could carry the wrong province). A lookup
// that fails contributes nothing, so the caller then sends no province and leaves
// whatever CDC already holds.
func (f PersonalFlow) ResolveProvinces(ctx context.Context, pageURL, permanentCity, mailingCity string) map[string]string {
	wanted := map[string]string{}
	if c := strings.TrimSpace(permanentCity); c != "" {
		wanted["P52_PERMANENT_CITY"] = c
	}
	if c := strings.TrimSpace(mailingCity); c != "" {
		wanted["P52_CURRENT_MAILING_CITY"] = c
	}
	if len(wanted) == 0 {
		return map[string]string{}
	}
	out := map[string]string{}
	ask := map[string]string{}
	for cityItem, city := range wanted {
		if f.ProvinceCache != nil {
			if code, ok := f.ProvinceCache.Get(city); ok {
				out[provinceFromCity[cityItem]] = code
				continue
			}
		}
		ask[cityItem] = city
	}
	if len(ask) == 0 {
		return out
	}
	read := make([]string, 0, len(ask))
	for cityItem := range ask {
		read = append(read, provinceFromCity[cityItem])
	}
	got, err := mappedDerive(ctx, f.S, pageURL, ask, read)
	if err != nil { // best-effort by design
		return out
	}
	for cityItem, city := range ask {
		code := strings.TrimSpace(got[provinceFromCity[cityItem]])
		if code != "" {
			if f.ProvinceCache != nil {
				f.ProvinceCache.Set(city, code)
			}
			out[provinceFromCity[cityItem]] = code
		}
	}
	return out
}

// ProvinceCache is a process-local, append-only city->province-code cache.
type ProvinceCache struct {
	mu sync.RWMutex
	m  map[string]string
}

// NewProvinceCache returns an empty cache.
func NewProvinceCache() *ProvinceCache { return &ProvinceCache{m: map[string]string{}} }

func (c *ProvinceCache) Get(city string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.m[city]
	return v, ok
}

func (c *ProvinceCache) Set(city, code string) {
	c.mu.Lock()
	c.m[city] = code
	c.mu.Unlock()
}
