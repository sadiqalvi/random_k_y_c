package steps

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/journey"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/worker"
)

// Documents is the CGP document job handler. Sub-steps (payload.sub_step):
//
//	list     read hub document rows + dialog URLs (read-only)
//	view     fetch stored file bytes (base64 in job result)
//	upload   attach a document and let CGP's widget commit it
//	delete   remove a document through CGP's own confirmation dialog
//
// R3: dialog URLs are minted on the investor-documents hub. list discovers them;
// upload/delete/view may carry dialog_url explicitly or resolve via kind + hub.
type documentsPayload struct {
	Password  string `json:"password"`
	SubStep   string `json:"sub_step"`
	DialogURL string `json:"dialog_url"`
	Instance  string `json:"instance,omitempty"`
	Kind      string `json:"kind,omitempty"`

	// upload
	FileBase64  string `json:"file_base64,omitempty"`
	Filename    string `json:"filename,omitempty"`
	ContentType string `json:"content_type,omitempty"`

	// delete / view
	PageID string `json:"page_id,omitempty"`
}

// Documents returns the document-upload handler.
func Documents(prov IdentitySessionProvider, st store.Store) worker.Handler {
	return func(ctx context.Context, job store.Job) error {
		var p documentsPayload
		_ = json.Unmarshal(job.Payload, &p)
		if p.SubStep == "" {
			p.SubStep = "list"
		}
		if p.Password == "" {
			return worker.Terminal("documents: no CGP password — send one, park one (PUT .../credentials), or link the saved one (POST .../credentials/link)")
		}
		app, err := st.GetApplication(ctx, job.Tenant, job.ApplicationID)
		if err != nil {
			return worker.Terminal("documents: application not found")
		}

		sess, instance, release, err := openWarm(ctx, prov, SessionKey(job.Tenant, app.CNIC), p.Password)
		if err != nil {
			if isBadCredentials(err) {
				return worker.Terminal("documents: CGP login failed (bad credentials?)")
			}
			return err
		}
		defer release()
		p.Instance = preferInstance(instance, p.Instance)

		docSess, ok := sess.(cgp.DocumentSession)
		if !ok {
			// IdentitySession includes Get; DocumentSession adds Upload/GetBytes/ReadButtons.
			// liveBrowserSession implements both; fall back for list (Get-only).
			if p.SubStep != "list" {
				return worker.Terminal("documents: session does not support document I/O")
			}
		}
		flow := cgp.DocumentsFlow{S: docSess}

		hubURL := cgp.HubPath
		if p.Instance != "" {
			hubURL += "?session=" + p.Instance
		}

		switch p.SubStep {
		case "list":
			html, err := cgp.MapGet(ctx, sess, hubURL)
			if err != nil {
				return classify(err)
			}
			rows := cgp.ParseDocumentRows(html)
			links := cgp.ParseHub(html)
			noteHub(ctx, st, job.Tenant, job.ApplicationID, rows, "")
			result, _ := json.Marshal(map[string]any{
				"ok": true, "sub_step": "list",
				"documents":    rows,
				"requirements": journey.Documents(rows),
				"dialog_urls":  links.ByOp,
			})
			setJobResult(ctx, st, job.ID, string(result))
			return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "documents:listed")

		case "view":
			pageID := p.PageID
			if pageID == "" && p.Kind != "" {
				pageID = cgp.DocumentPages[p.Kind]
			}
			if pageID == "" {
				return worker.Terminal("documents/view: missing kind or page_id")
			}
			dialogURL := p.DialogURL
			if dialogURL == "" {
				html, err := cgp.MapGet(ctx, sess, hubURL)
				if err != nil {
					return classify(err)
				}
				dialogURL = cgp.ParseHub(html).GetOp(pageID, "V")
			}
			body, ct, err := flow.View(ctx, dialogURL, pageID)
			if err != nil {
				return classify(err)
			}
			result, _ := json.Marshal(map[string]any{
				"ok": true, "sub_step": "view", "kind": p.Kind, "page_id": pageID,
				"content_type": ct,
				"file_base64":  base64.StdEncoding.EncodeToString(body),
			})
			setJobResult(ctx, st, job.ID, string(result))
			return nil

		case "upload":
			if p.Kind == "" {
				return worker.Terminal("documents/upload: missing kind")
			}
			raw, err := base64.StdEncoding.DecodeString(p.FileBase64)
			if err != nil || len(raw) == 0 {
				return worker.Terminal("documents/upload: file_base64 missing or invalid")
			}
			dialogURL := p.DialogURL
			if dialogURL == "" {
				html, err := cgp.MapGet(ctx, sess, hubURL)
				if err != nil {
					return classify(err)
				}
				pageID := cgp.DocumentPages[p.Kind]
				dialogURL = cgp.ParseHub(html).GetOp(pageID, "U")
				if dialogURL == "" {
					dialogURL = cgp.ParseHub(html).Get(pageID)
				}
			}
			if _, err := flow.Upload(ctx, dialogURL, cgp.DocumentUploadAnswers{
				Kind: p.Kind, FileBytes: raw, Filename: p.Filename, ContentType: p.ContentType,
			}); err != nil {
				return classify(err)
			}
			setJobResult(ctx, st, job.ID, okResult("upload", p.Kind+" uploaded"))
			return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "documents:"+p.Kind+":uploaded")

		case "delete":
			pageID := p.PageID
			if pageID == "" && p.Kind != "" {
				pageID = cgp.DocumentPages[p.Kind]
			}
			dialogURL := p.DialogURL
			if dialogURL == "" {
				html, err := cgp.MapGet(ctx, sess, hubURL)
				if err != nil {
					return classify(err)
				}
				dialogURL = cgp.ParseHub(html).GetOp(pageID, "D")
			}
			if _, err := flow.Delete(ctx, dialogURL, pageID); err != nil {
				return classify(err)
			}
			setJobResult(ctx, st, job.ID, okResult("delete", pageID+" deleted"))
			return st.UpdateProgress(ctx, job.Tenant, job.ApplicationID, "documents:"+pageID+":deleted")
		}
		return worker.Terminal("documents: unknown sub_step " + p.SubStep)
	}
}

// DocumentsLane is the documents lane (pages 67–120 via the investor-documents
// hub). Uploads are the slowest CDC operation, hence the longer timeout.
func DocumentsLane(d Deps) worker.Lane {
	return worker.Lane{
		Name: "page-67-120-documents", Page: "pages 67–120 (documents)",
		Handlers:   map[string]worker.Handler{"documents": Documents(d.Identity, d.Store)},
		Workers:    2,
		JobTimeout: 6 * time.Minute,
	}
}
