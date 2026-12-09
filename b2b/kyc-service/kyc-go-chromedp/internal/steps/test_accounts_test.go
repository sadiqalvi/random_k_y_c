package steps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

type xorSealer struct{}

func (xorSealer) Seal(_ context.Context, aad, plain []byte) ([]byte, error) {
	out := append(append([]byte{}, aad...), 0xff)
	for _, b := range plain {
		out = append(out, b^0x21)
	}
	return out, nil
}
func (xorSealer) Open(_ context.Context, aad, sealed []byte) ([]byte, error) {
	if !bytes.HasPrefix(sealed, append(append([]byte{}, aad...), 0xff)) {
		return nil, errors.New("wrong account")
	}
	var out []byte
	for _, b := range sealed[len(aad)+1:] {
		out = append(out, b^0x21)
	}
	return out, nil
}

func saveAccount(t *testing.T, st *store.Memory, cnic, password, label, stage string, active bool) string {
	t.Helper()
	fp, sealed, err := store.SealTestAccount(context.Background(), xorSealer{}, cnic, password)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCDCTestAccount(context.Background(), store.CDCTestAccount{Fingerprint: fp, Label: label, Stage: stage, Sealed: sealed, Active: active}); err != nil {
		t.Fatal(err)
	}
	return fp
}

// Owner, 2026-10-31: an account added on the admin dashboard is walked that
// night; the file's accounts still work; at most five.
func TestWalkIdentitiesFromTheAdminAndTheFile(t *testing.T) {
	st := store.NewMemory()
	saveAccount(t, st, "4210100000011", "p1", "admin-one", store.StageFormSaved, true)
	saveAccount(t, st, "4210100000022", "p2", "paused", store.StageRegistered, false)
	saveAccount(t, st, "4210100000033", "", "fresh-one", store.StageFresh, true)
	file := filepath.Join(t.TempDir(), "ids.json")
	raw, _ := json.Marshal(map[string]any{"test_ids": []map[string]string{
		{"cnic": "4210100000011", "password": "p1", "label": "admin-one", "stage": "form_saved"},
		{"cnic": "4210100000044", "password": "p4", "label": "file-one", "stage": "submitted"},
	}})
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	rc := RuntimeConfig{Store: st, TestAccountSealer: xorSealer{}}
	ids, err := walkIdentities(context.Background(), rc, file)
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, id := range ids {
		labels = append(labels, id.Label)
	}
	if len(ids) != 2 || ids[0].Label != "admin-one" || ids[0].Password != "p1" || ids[1].Label != "file-one" {
		t.Fatalf("walked %v", labels)
	}
	// Without a file, the admin's accounts alone.
	if ids, err := walkIdentities(context.Background(), rc, ""); err != nil || len(ids) != 1 {
		t.Fatalf("%v %v", ids, err)
	}
	// Without the vault key or accounts: a clear error.
	if _, err := walkIdentities(context.Background(), RuntimeConfig{Store: store.NewMemory()}, ""); err == nil {
		t.Fatal("no accounts must be an error")
	}
}

// The status check of one of the owner's test accounts may use its saved
// password when the vault has none; nothing else changes.
func TestTestAccountStatusPassword(t *testing.T) {
	st := store.NewMemory()
	ctx := context.Background()
	saveAccount(t, st, "4210156297009", "test-pw", "request-sent-needs-fix", store.StageBrokerDone, true)
	app, _ := st.CreateApplication(ctx, store.Application{Tenant: "T1", CNIC: "4210156297009", Status: "SUBMITTED"})
	other, _ := st.CreateApplication(ctx, store.Application{Tenant: "T1", CNIC: "4210100000099", Status: "SUBMITTED"})
	vaultHook := func(_ context.Context, j store.Job) (store.Job, error) { return j, nil }
	prepare := TestAccountStatusPassword(vaultHook, st, xorSealer{})
	password := func(j store.Job) string {
		var p struct {
			Password string `json:"password"`
		}
		_ = json.Unmarshal(j.Payload, &p)
		return p.Password
	}
	job, err := prepare(ctx, store.Job{Tenant: "T1", ApplicationID: app.ID, Step: StatusScanStep, Payload: json.RawMessage(`{}`)})
	if err != nil || password(job) != "test-pw" {
		t.Fatalf("status check of a test account: %q %v", password(job), err)
	}
	job, _ = prepare(ctx, store.Job{Tenant: "T1", ApplicationID: app.ID, Step: StatusScanStep, Payload: json.RawMessage(`{"password":"from-vault"}`)})
	if password(job) != "from-vault" {
		t.Fatal("the vault's password must win")
	}
	job, _ = prepare(ctx, store.Job{Tenant: "T1", ApplicationID: app.ID, Step: "submission", Payload: json.RawMessage(`{}`)})
	if password(job) != "" {
		t.Fatal("only the status check may use a test account's password")
	}
	job, _ = prepare(ctx, store.Job{Tenant: "T1", ApplicationID: other.ID, Step: StatusScanStep, Payload: json.RawMessage(`{}`)})
	if password(job) != "" {
		t.Fatal("an applicant who is not a test account gets nothing")
	}
}
