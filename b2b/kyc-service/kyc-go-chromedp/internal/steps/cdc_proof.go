package steps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/pypsx/kyc-go-chromedp/internal/autorepair"
	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
	"github.com/pypsx/kyc-go-chromedp/internal/cgp"
	"github.com/pypsx/kyc-go-chromedp/internal/store"
	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// collectObserver keeps a proof's readings in memory. They are evidence for one
// candidate only and are not recorded as watcher observations: a candidate's
// version is not active, and a proof must not open or close change events.
type collectObserver struct {
	mu  sync.Mutex
	out []cdcmap.Observation
}

func (c *collectObserver) Observe(_ context.Context, o cdcmap.Observation) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out = append(c.out, o)
	return nil
}
func (c *collectObserver) BeforeWrite(context.Context, string) error {
	return errors.New("CDC proof read is read-only")
}

// ProofReader is the repair runner's stage-2 proof (AUTONOMOUS_REPAIR_PLAN 3.6
// step 2): the daily walk's sign-in and read-only transport, with the candidate
// map pinned. Nothing is filled, uploaded or submitted.
type ProofReader struct{ RC RuntimeConfig }

func (p ProofReader) ReadPages(ctx context.Context, id autorepair.Identity, candidate *cdcmap.Snapshot, pages []string) ([]cdcmap.Observation, error) {
	if p.RC.Pool == nil {
		return nil, errors.New("CDC proof needs a browser pool")
	}
	if id.Password == "" && id.PasswordFrom != nil {
		password, err := id.PasswordFrom(ctx)
		if err != nil || password == "" {
			return nil, errors.New("CDC proof identity's saved password unavailable")
		}
		id.Password = password
	}
	if candidate == nil || len(cgp.Digits(id.CNIC)) != 13 || id.Password == "" {
		return nil, errors.New("invalid CDC proof identity")
	}
	col := &collectObserver{}
	caller := cdcmap.WithObserver(cdcmap.WithSnapshot(ctx, candidate), col)
	if _, err := walkRegisteredIdentity(caller, p.RC, walkIdentity{CNIC: id.CNIC, Password: id.Password}, 0); err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, page := range pages {
		want[page] = true
	}
	col.mu.Lock()
	defer col.mu.Unlock()
	var out []cdcmap.Observation
	for _, o := range col.out {
		if len(want) == 0 || want[o.Page] {
			out = append(out, o)
		}
	}
	return out, nil
}

// LoadRepairIdentities reads TEST_IDS_FILE for the proof runner: registered
// accounts with an optional label and stage. Credentials stay in memory.
func LoadRepairIdentities(path string) ([]autorepair.Identity, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("CDC repair identity file unavailable")
	}
	var fixture struct {
		IDs []walkIdentity `json:"test_ids"`
	}
	if json.Unmarshal(raw, &fixture) != nil || len(fixture.IDs) < 1 || len(fixture.IDs) > 5 {
		return nil, errors.New("CDC repair needs one to five test accounts")
	}
	entries := ledgerEntries(fixture.IDs)
	out := make([]autorepair.Identity, 0, len(fixture.IDs))
	for i, id := range fixture.IDs {
		if len(cgp.Digits(id.CNIC)) != 13 || id.Password == "" {
			return nil, errors.New("invalid CDC repair identity")
		}
		out = append(out, autorepair.Identity{Label: entries[i].Label, Stage: entries[i].Stage, CNIC: cgp.Digits(id.CNIC), Password: id.Password, Fingerprint: entries[i].Fingerprint})
	}
	return out, nil
}

// RepairLedgerEntries is the ledger view of the identities (no credentials).
func RepairLedgerEntries(ids []autorepair.Identity) []store.CDCTestIdentity {
	out := make([]store.CDCTestIdentity, 0, len(ids))
	for _, id := range ids {
		out = append(out, store.CDCTestIdentity{Fingerprint: id.Fingerprint, Label: id.Label, Stage: id.Stage})
	}
	return out
}

// RetainedPasswords opens a person's retained CDC password (vault.Vault).
type RetainedPasswords interface {
	GetRetained(ctx context.Context, cnic string) (vault.Secret, error)
}

// VaultRepairIdentities reads KYC_REPAIR_VAULT_IDS, "label:stage:cnic" entries
// separated by commas (local settings only, never git): test accounts whose CDC
// password pyPSX already keeps, retained and encrypted, after their own sign-in.
// The password is opened only when a proof signs in; it is never in a file or
// the environment (owner, 2026-10-30).
func VaultRepairIdentities(spec string, retained RetainedPasswords) ([]autorepair.Identity, error) {
	var out []autorepair.Identity
	for _, entry := range strings.Split(spec, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.Split(entry, ":")
		if len(parts) != 3 || len(cgp.Digits(parts[2])) != 13 {
			return nil, errors.New("KYC_REPAIR_VAULT_IDS entries are label:stage:cnic")
		}
		label, stage, cnic := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), cgp.Digits(parts[2])
		if label == "" {
			label = fmt.Sprintf("vault-id-%d", len(out)+1)
		}
		if !store.ValidStage(stage) {
			stage = store.StageUnknown
		}
		out = append(out, autorepair.Identity{Label: label, Stage: stage, CNIC: cnic, Fingerprint: store.TestIdentityFingerprint(cnic),
			PasswordFrom: func(ctx context.Context) (string, error) {
				s, err := retained.GetRetained(ctx, cnic)
				return s.Password, err
			}})
	}
	if len(out) > 5 {
		return nil, errors.New("CDC repair needs one to five test accounts")
	}
	return out, nil
}
