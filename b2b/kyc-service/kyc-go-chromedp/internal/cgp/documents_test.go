package cgp

import (
	"context"
	"errors"
	"testing"
)

func TestCGPSafeFilename(t *testing.T) {
	cases := map[string]string{
		"WhatsApp Image 2026-09-06 at 2.04.42 PM (1).jpeg": "WhatsApp Image 2026-09-06 at 2 04 42 PM (1).jpeg",
		"cnicback.png":     "cnicback.png",
		"/a/b/c.PNG":       "c.png",          // basename + lowercased ext
		"..pdf":            "cnic_front.pdf", // emptied stem falls back
		"weird#$%name.jpg": "weird name.jpg",
	}
	for in, want := range cases {
		if got := CGPSafeFilename(in, "cnic_front"); got != want {
			t.Errorf("CGPSafeFilename(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDocumentKindByPage(t *testing.T) {
	if DocumentPages["cnic_front"] != "67" {
		t.Errorf("cnic_front page = %q", DocumentPages["cnic_front"])
	}
	if DocumentKindByPage["76"] != "fatca_w9" {
		t.Errorf("page 76 kind = %q, want fatca_w9", DocumentKindByPage["76"])
	}
	// zakat split: 82 = affidavit (status 7), 81 = CZ-50 (status 6).
	if DocumentKindByPage["82"] != "zakat_declaration" || DocumentKindByPage["81"] != "zakat_cz50" {
		t.Error("zakat page split wrong")
	}
}

func TestParseViewTarget_BaseHref(t *testing.T) {
	dialog := "https://www.asaanconnect.com/cdc/cgp/r/centralized-gateway-portal/upload-cnic-front?p67_operation=V"
	html := `<head><base href="/cdc/" /></head><body>` +
		`<iframe src="f?p=101:0:SESS:APPLICATION_PROCESS=Cnic_Front_Admin:NO"></iframe></body>`
	got := ParseViewTarget(html, dialog)
	want := "https://www.asaanconnect.com/cdc/f?p=101:0:SESS:APPLICATION_PROCESS=Cnic_Front_Admin:NO"
	if got != want {
		t.Errorf("view target = %q, want %q (must honour <base href>)", got, want)
	}
}

func TestParseViewTarget_NoIframe(t *testing.T) {
	if got := ParseViewTarget(`<body>nothing stored</body>`, "https://x/y"); got != "" {
		t.Errorf("no iframe should return \"\" (nothing stored), got %q", got)
	}
}

func TestSniffContentType(t *testing.T) {
	// A JPEG body reported as PNG (CDC echoes the type it was given) → bytes win.
	if got := SniffContentType([]byte("\xff\xd8\xff\xe0junk"), "image/png"); got != "image/jpeg" {
		t.Errorf("sniff = %q, want image/jpeg (bytes over header)", got)
	}
	if got := SniffContentType([]byte("%PDF-1.7"), "application/octet-stream"); got != "application/pdf" {
		t.Errorf("pdf sniff = %q", got)
	}
	// Unknown magic → keep reported.
	if got := SniffContentType([]byte("zzz"), "text/plain"); got != "text/plain" {
		t.Errorf("unknown magic should keep reported, got %q", got)
	}
}

func TestFindConfirmButton(t *testing.T) {
	// Pass 1: onclick fires request:'Delete' → recognised even amid a relabel.
	buttons := []Button{
		{Label: "Back", OnClick: "apex.submit({request:'Cancel',validate:true})"},
		{Label: "Delete File", OnClick: "apex.submit({request:'Delete',validate:true})"},
		{Label: "Preview", OnClick: "apex.submit({request:'Preview'})"},
	}
	if b := FindConfirmButton(buttons); b == nil || b.Label != "Delete File" {
		t.Fatalf("confirm = %v, want Delete File (by request:'Delete')", b)
	}

	// Pass 2 (no request:'Delete'): elimination leaves one candidate.
	elim := []Button{
		{Label: "Back", OnClick: "apex.submit({request:'Cancel'})"},
		{Label: "Remove", OnClick: "apex.submit({request:'DoIt'})"},
		{Label: "Preview", OnClick: "apex.submit({request:'Preview'})"},
	}
	if b := FindConfirmButton(elim); b == nil || b.Label != "Remove" {
		t.Fatalf("elimination confirm = %v, want Remove", b)
	}

	// Ambiguous (two non-back-out, non-read-only) → refuse (nil).
	ambiguous := []Button{
		{Label: "Back", OnClick: "apex.submit({request:'Cancel'})"},
		{Label: "Remove", OnClick: "x"},
		{Label: "Erase", OnClick: "y"},
	}
	if b := FindConfirmButton(ambiguous); b != nil {
		t.Errorf("ambiguous must refuse (nil), got %v", b)
	}

	// Only back-out buttons → nil (no delete offered).
	if b := FindConfirmButton([]Button{{Label: "Back", OnClick: "apex.submit({request:'Cancel'})"}}); b != nil {
		t.Errorf("only back-outs must return nil, got %v", b)
	}
}

// --- flow driver -----------------------------------------------------------

type fakeDocSession struct {
	uploads   []UploadSpec
	submits   []SubmitSpec
	buttons   []Button
	getHTML   string
	bytesBody []byte
	bytesType string
	uploadErr error
}

func (f *fakeDocSession) Get(context.Context, string) (string, error) { return f.getHTML, nil }
func (f *fakeDocSession) GetBytes(context.Context, string) ([]byte, string, error) {
	return f.bytesBody, f.bytesType, nil
}
func (f *fakeDocSession) Upload(_ context.Context, _ string, spec UploadSpec) (SubmitResult, error) {
	f.uploads = append(f.uploads, spec)
	return SubmitResult{OK: true}, f.uploadErr
}
func (f *fakeDocSession) ReadButtons(context.Context, string) ([]Button, error) {
	return f.buttons, nil
}
func (f *fakeDocSession) Submit(_ context.Context, s SubmitSpec) (SubmitResult, error) {
	f.submits = append(f.submits, s)
	return SubmitResult{OK: true}, nil
}

func TestDocumentsFlow_Upload(t *testing.T) {
	fs := &fakeDocSession{}
	flow := DocumentsFlow{S: fs}
	_, err := flow.Upload(context.Background(), "https://x/dialog?dialogCs=abc", DocumentUploadAnswers{
		Kind: "cnic_front", FileBytes: []byte("img"), Filename: "my cnic!.JPG",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs.uploads) != 1 {
		t.Fatalf("want 1 upload, got %d", len(fs.uploads))
	}
	up := fs.uploads[0]
	if up.PageID != "67" {
		t.Errorf("page id = %q, want 67", up.PageID)
	}
	if up.Filename != "my cnic.jpg" {
		t.Errorf("filename not sanitised: %q", up.Filename)
	}
	if up.ContentType != "image/jpeg" {
		t.Errorf("default content type = %q", up.ContentType)
	}
}

func TestDocumentsFlow_UploadUnknownKindAndMissingURL(t *testing.T) {
	flow := DocumentsFlow{S: &fakeDocSession{}}
	if _, err := flow.Upload(context.Background(), "", DocumentUploadAnswers{Kind: "cnic_front"}); err == nil {
		t.Error("missing dialog URL must error (never construct it)")
	}
	var se *StepError
	if _, err := flow.Upload(context.Background(), "https://x/d", DocumentUploadAnswers{Kind: "nope"}); !errors.As(err, &se) {
		t.Errorf("unknown kind must be a StepError, got %v", err)
	}
}

func TestDocumentsFlow_View(t *testing.T) {
	fs := &fakeDocSession{
		getHTML:   `<base href="/cdc/"><iframe src="f?p=101:0:S:APPLICATION_PROCESS=Cnic_Front_Admin:NO"></iframe>`,
		bytesBody: []byte("\xff\xd8\xffbody"), bytesType: "image/png", // reported png, real jpeg
	}
	flow := DocumentsFlow{S: fs}
	body, ct, err := flow.View(context.Background(), "https://www.asaanconnect.com/cdc/cgp/r/x/upload-cnic-front?p67_operation=V", "67")
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "\xff\xd8\xffbody" || ct != "image/jpeg" {
		t.Errorf("view = %q %q (bytes should override reported type)", body, ct)
	}
}

func TestDocumentsFlow_ViewHTMLIsError(t *testing.T) {
	fs := &fakeDocSession{
		getHTML:   `<iframe src="f?p=1"></iframe>`,
		bytesBody: []byte("<html>login</html>"), bytesType: "text/html",
	}
	flow := DocumentsFlow{S: fs}
	if _, _, err := flow.View(context.Background(), "https://x/d", "67"); err == nil {
		t.Error("HTML instead of a file must error (session likely expired)")
	}
}

func TestDocumentsFlow_Delete(t *testing.T) {
	fs := &fakeDocSession{buttons: []Button{
		{Label: "Back", OnClick: "apex.submit({request:'Cancel'})"},
		{Label: "Delete File", OnClick: "apex.submit({request:'Delete'})"},
	}}
	flow := DocumentsFlow{S: fs}
	if _, err := flow.Delete(context.Background(), "https://x/d", "67"); err != nil {
		t.Fatal(err)
	}
	if len(fs.submits) != 1 || fs.submits[0].ClickLabel != "Delete File" {
		t.Fatalf("delete should click the confirm button, got %+v", fs.submits)
	}
}

func TestDocumentsFlow_DeleteAmbiguousRefuses(t *testing.T) {
	fs := &fakeDocSession{buttons: []Button{{Label: "Erase", OnClick: "x"}, {Label: "Remove", OnClick: "y"}}}
	flow := DocumentsFlow{S: fs}
	if _, err := flow.Delete(context.Background(), "https://x/d", "67"); err == nil {
		t.Error("ambiguous delete dialog must refuse rather than guess")
	}
	if len(fs.submits) != 0 {
		t.Error("must not submit when the confirm button is ambiguous")
	}
}
