package cgp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

func renamedSnapshot(t *testing.T) *cdcmap.Snapshot {
	t.Helper()
	var pages []cdcmap.Page
	if err := json.Unmarshal(cdcmap.Baseline().Encode(), &pages); err != nil {
		t.Fatal(err)
	}
	for i := range pages {
		if pages[i].ID == "52" {
			f := pages[i].Fields["P52_FULL_NAME"]
			f.Name = "P52_APPLICANT_NAME"
			f.Variants = nil
			pages[i].Fields["P52_FULL_NAME"] = f
			pages[i].Path = "/cdc/cgp/r/centralized-gateway-portal/personal-information"
			a := pages[i].Actions["Next_Personal"]
			a.Request = "Continue_Personal"
			pages[i].Actions["Next_Personal"] = a
		}
	}
	raw, _ := json.Marshal(pages)
	s, err := cdcmap.DecodeArtifact(raw)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPinnedMapTranslatesWithoutChangingValuesOrGuards(t *testing.T) {
	snapshot := renamedSnapshot(t)
	ctx := cdcmap.WithSnapshot(context.Background(), snapshot)
	s := &fakeSession{}
	input := map[string]string{"P52_FULL_NAME": "P52_FULL_NAME"}
	_, err := mappedSubmit(ctx, s, SubmitSpec{URL: PersonalPage + "?session=opaque", PageID: "52", Request: "Next_Personal", Items: input, ExpectRedirect: true, SkipNavigate: true, RequireItem: "P52_FULL_NAME", FireChangeFor: []string{"P52_FULL_NAME"}, AwaitChangeRequests: true, SkipValidate: true})
	if err != nil {
		t.Fatal(err)
	}
	got := s.submits[0]
	if got.Items["P52_APPLICANT_NAME"] != "P52_FULL_NAME" || input["P52_FULL_NAME"] != "P52_FULL_NAME" {
		t.Fatal("mapping changed a value or caller map")
	}
	if got.Request != "Continue_Personal" || !strings.Contains(got.URL, "/personal-information?session=opaque") || got.CDCMapVersion != snapshot.Version() {
		t.Fatal("pinned map not used")
	}
	if !got.SkipNavigate || !got.AwaitChangeRequests || !got.SkipValidate || got.RequireItem != "P52_APPLICANT_NAME" || got.FireChangeFor[0] != "P52_APPLICANT_NAME" {
		t.Fatal("protected guards changed")
	}
	_, err = mappedSubmit(context.Background(), s, SubmitSpec{URL: PersonalPage, PageID: "52", Request: "Next_Personal", Items: input, ExpectRedirect: true})
	if err != nil || s.submits[1].Request != "Next_Personal" {
		t.Fatal("one job changed another job's map")
	}
}

type mapGetter struct{ url string }

func (g *mapGetter) Get(_ context.Context, u string) (string, error) {
	g.url = u
	return `<input id="P52_APPLICANT_NAME" name="P52_APPLICANT_NAME" value="P52_APPLICANT_NAME"><span>P52_APPLICANT_NAME</span>`, nil
}
func TestMappedReadRewritesOnlyIdentifiers(t *testing.T) {
	s := &mapGetter{}
	ctx := cdcmap.WithSnapshot(context.Background(), renamedSnapshot(t))
	body, err := mappedGet(ctx, s, PersonalPage)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `id="P52_FULL_NAME" name="P52_FULL_NAME" value="P52_APPLICANT_NAME"`) || !strings.Contains(body, `<span>P52_APPLICANT_NAME</span>`) {
		t.Fatal("read mapping changed personal data")
	}
}

func TestMappedReadPreservesAttributeLookingApplicantText(t *testing.T) {
	b := binding(cdcmap.WithSnapshot(context.Background(), renamedSnapshot(t)))
	body := `<input id="P52_APPLICANT_NAME" value='id="P52_APPLICANT_NAME"'><script>const text='<input id="P52_APPLICANT_NAME">';</script><!-- id="P52_APPLICANT_NAME" --><label for='P52_APPLICANT_NAME'>name="P52_APPLICANT_NAME"</label>`
	want := `<input id="P52_FULL_NAME" value='id="P52_APPLICANT_NAME"'><script>const text='<input id="P52_APPLICANT_NAME">';</script><!-- id="P52_APPLICANT_NAME" --><label for='P52_FULL_NAME'>name="P52_APPLICANT_NAME"</label>`
	if got := b.normalizeIdentifiers(body); got != want {
		t.Fatal("attribute translation changed applicant text, script or comment")
	}
}
