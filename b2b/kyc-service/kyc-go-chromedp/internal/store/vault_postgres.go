package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pypsx/kyc-go-chromedp/internal/vault"
)

// VaultStore adapts *Postgres to vault.SecretStore, persisting encrypted credential
// records in kyc_credential_vault. It stores only ciphertext + a wrapped data key
// — never plaintext, and never the KMS master key. Kept in the store package (next
// to the pool + migration) so the vault package has no database dependency.
type VaultStore struct{ pg *Postgres }

// VaultStore returns a vault.SecretStore backed by this pool.
func (p *Postgres) VaultStore() *VaultStore { return &VaultStore{pg: p} }

var _ vault.SecretStore = (*VaultStore)(nil)

func (v *VaultStore) PutRecord(ctx context.Context, r vault.Record) error {
	_, err := v.pg.pool.Exec(ctx, `
		INSERT INTO kyc_credential_vault
			(tenant, application_id, key_id, wrapped_data_key, nonce, ciphertext, created_at, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (tenant, application_id) DO UPDATE SET
			key_id           = EXCLUDED.key_id,
			wrapped_data_key = EXCLUDED.wrapped_data_key,
			nonce            = EXCLUDED.nonce,
			ciphertext       = EXCLUDED.ciphertext,
			created_at       = EXCLUDED.created_at,
			expires_at       = EXCLUDED.expires_at`,
		r.Tenant, r.ApplicationID, r.KeyID, r.WrappedDataKey, r.Nonce, r.Ciphertext, r.CreatedAt, r.ExpiresAt)
	return err
}

func (v *VaultStore) GetRecord(ctx context.Context, tenant, appID string) (vault.Record, error) {
	var r vault.Record
	err := v.pg.pool.QueryRow(ctx, `
		SELECT tenant, application_id, key_id, wrapped_data_key, nonce, ciphertext, created_at, expires_at
		FROM kyc_credential_vault WHERE tenant=$1 AND application_id=$2`, tenant, appID).
		Scan(&r.Tenant, &r.ApplicationID, &r.KeyID, &r.WrappedDataKey, &r.Nonce, &r.Ciphertext, &r.CreatedAt, &r.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return vault.Record{}, vault.ErrNotFound
	}
	return r, err
}

func (v *VaultStore) DeleteRecord(ctx context.Context, tenant, appID string) error {
	_, err := v.pg.pool.Exec(ctx, `DELETE FROM kyc_credential_vault WHERE tenant=$1 AND application_id=$2`, tenant, appID)
	return err
}

func (v *VaultStore) DeleteExpired(ctx context.Context, now time.Time) (int, error) {
	tag, err := v.pg.pool.Exec(ctx, `DELETE FROM kyc_credential_vault WHERE expires_at <= $1`, now)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

var _ vault.RetainedStore = (*VaultStore)(nil)

func (v *VaultStore) PutRetained(ctx context.Context, r vault.RetainedRecord) error {
	_, err := v.pg.pool.Exec(ctx, `
		INSERT INTO kyc_retained_credentials
			(cnic, key_id, wrapped_data_key, nonce, ciphertext, origin_tenant, origin_application_id, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8)
		ON CONFLICT (cnic) DO UPDATE SET
			key_id                = EXCLUDED.key_id,
			wrapped_data_key      = EXCLUDED.wrapped_data_key,
			nonce                 = EXCLUDED.nonce,
			ciphertext            = EXCLUDED.ciphertext,
			origin_tenant         = EXCLUDED.origin_tenant,
			origin_application_id = EXCLUDED.origin_application_id,
			updated_at            = EXCLUDED.updated_at`,
		r.CNIC, r.KeyID, r.WrappedDataKey, r.Nonce, r.Ciphertext, r.OriginTenant, r.OriginApplicationID, r.UpdatedAt)
	return err
}

func (v *VaultStore) GetRetained(ctx context.Context, cnic string) (vault.RetainedRecord, error) {
	var r vault.RetainedRecord
	err := v.pg.pool.QueryRow(ctx, `
		SELECT cnic, key_id, wrapped_data_key, nonce, ciphertext, origin_tenant, origin_application_id, created_at, updated_at
		FROM kyc_retained_credentials WHERE cnic=$1`, cnic).
		Scan(&r.CNIC, &r.KeyID, &r.WrappedDataKey, &r.Nonce, &r.Ciphertext, &r.OriginTenant, &r.OriginApplicationID, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return vault.RetainedRecord{}, vault.ErrNotFound
	}
	return r, err
}

func (v *VaultStore) DeleteRetained(ctx context.Context, cnic string) error {
	_, err := v.pg.pool.Exec(ctx, `DELETE FROM kyc_retained_credentials WHERE cnic=$1`, cnic)
	return err
}
