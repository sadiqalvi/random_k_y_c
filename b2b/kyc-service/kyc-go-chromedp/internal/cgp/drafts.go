package cgp

import (
	"context"
	"fmt"
)

// CGP "Save As Draft" process names — port of flow/drafts.py.
//
// A draft save is the same request as the advance (same URL, same items) with a
// different process name. It does not advance the application. validate must be
// false (SkipValidate): the real button never sets validate:true.

// draftKey is (page, sub-step); empty step means the page has only one.
type draftKey struct {
	Page string
	Step string
}

// DraftRequests maps (page, sub-step) -> APEX process name (flow/drafts.DRAFT_REQUESTS).
var DraftRequests = map[draftKey]string{
	{"50", ""}:  "Save_as_Draft",
	{"52", "1"}: "Save_as_Draft_Personal",
	{"52", "2"}: "Save_as_Draft_Contact",
	{"54", "1"}: "Save_as_Draft_profession",
	{"54", "3"}: "Save_as_Draft_nominee",
	{"54", "4"}: "Save_as_Draft_zakat",
	{"55", "1"}: "Save_as_Draft_fatca",
	{"55", "2"}: "Save_as_Draft_sdd",
	{"62", ""}:  "Draft",
}

// DraftRequest returns the Save As Draft process name for page/step
// (flow/drafts.draft_request). Refuses unknown combinations rather than guessing.
func DraftRequest(page, step string) (string, error) {
	name, ok := DraftRequests[draftKey{Page: page, Step: step}]
	if !ok {
		return "", &StepError{Page: page, Request: "SaveAsDraft",
			Message: fmt.Sprintf("page %s%s has no Save As Draft process",
				page, func() string {
					if step == "" {
						return ""
					}
					return " sub-step " + step
				}())}
	}
	return name, nil
}

// SaveDraft submits the page's draft process without advancing
// (flow/drafts.save_draft). Items are filtered through AnsweredOnly.
func SaveDraft(ctx context.Context, s Session, pageURL, page, step string, items map[string]string) (SubmitResult, error) {
	req, err := DraftRequest(page, step)
	if err != nil {
		return SubmitResult{}, err
	}
	return mappedSubmit(ctx, s, SubmitSpec{
		URL: pageURL, PageID: page, Request: req,
		Items:          AnsweredOnly(items),
		ExpectRedirect: true,
		SkipValidate:   true,
	})
}

// SaveDraftExact is SaveDraft with the blanks kept: the draft probe must be able to
// put an empty answer back as empty (steps/draft_probe.go). fire names the items whose
// own change action runs first. No applicant's path uses it.
func SaveDraftExact(ctx context.Context, s Session, pageURL, page, step string, items map[string]string, fire ...string) (SubmitResult, error) {
	req, err := DraftRequest(page, step)
	if err != nil {
		return SubmitResult{}, err
	}
	return mappedSubmit(ctx, s, SubmitSpec{
		URL: pageURL, PageID: page, Request: req, Items: items, FireChangeFor: fire,
		ExpectRedirect: true, SkipValidate: true,
	})
}
