package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/pypsx/kyc-go-chromedp/internal/ledger"
)

//go:embed migrations/0001_init.sql
var schemaSQL string

//go:embed migrations/0002_credential_vault.sql
var vaultSchemaSQL string

//go:embed migrations/0003_job_result.sql
var jobResultSQL string

//go:embed migrations/0004_portal_facts.sql
var portalFactsSQL string

//go:embed migrations/0005_lanes_status_scan.sql
var lanesSQL string

//go:embed migrations/0006_retained_credentials.sql
var retainedCredsSQL string

//go:embed migrations/0007_drafts.sql
var draftsSQL string

//go:embed migrations/0008_broker_tracking.sql
var trackingSQL string

//go:embed migrations/0009_agent_runs.sql
var agentRunsSQL string

//go:embed migrations/0010_agent_schedule.sql
var agentScheduleSQL string

//go:embed migrations/0011_broker_applications.sql
var brokerApplicationsSQL string

//go:embed migrations/0012_identity_claim_fence.sql
var identityClaimSQL string

//go:embed migrations/0013_managed_custody.sql
var managedSQL string

//go:embed migrations/0014_trading_key_binding.sql
var tradingKeySQL string

// Postgres is the production Store, backed by a pgx pool.
type Postgres struct {
	pool *pgxpool.Pool
	// docs seals uploaded documents (SetDocumentSealer); docTTL is how long one
	// is kept after its upload.
	docs   DocumentSealer
	docTTL time.Duration
}

// migrations is the schema, in order. Each file is idempotent and runs at every start.
func migrations() []string {
	return []string{schemaSQL, vaultSchemaSQL, jobResultSQL, portalFactsSQL, lanesSQL, retainedCredsSQL, draftsSQL, trackingSQL, agentRunsSQL, agentScheduleSQL, brokerApplicationsSQL, identityClaimSQL, managedSQL, tradingKeySQL, partnerUISchema, cdcMapsSQL, cdcObservationsSQL, documentSealingSQL, cdcRepairsSQL, repairUsageSQL, brokerRequestSQL, testAccountsSQL, legalDocumentsSQL, runLogSQL, errorLogSQL, cdcResponsesSQL, canonicalStateSQL, onboardingModeSQL, custodySplitSQL, partnerSettingsSQL, listsSavedDedupSQL, unboundSQL, opsHoldSQL}
}

// migrationLock is the Postgres advisory lock a KYC process holds while it applies
// the schema and seeds the map (known-issues #470). Two processes starting at once
// on an empty database both ran the migrations, and one stopped with "duplicate key
// value violates unique constraint pg_type_typname_nsp_index": CREATE TABLE IF NOT
// EXISTS is not safe against itself (found by the first scripts/rehearse.sh,
// 2026-11-24). Production starts kyc-api, then kyc-worker seconds later; a restart
// policy or a deploy that starts both at once could meet it. The key is fixed
// ("kyc_migr") and shared by every process on the database.
const migrationLock int64 = 0x6b79635f6d696772

// NewPostgres opens a pool and applies the (idempotent) schema, one process at a time.
func NewPostgres(ctx context.Context, dsn string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	p := &Postgres{pool: pool}
	if err := migrate(ctx, dsn, p); err != nil {
		pool.Close()
		return nil, err
	}
	return p, nil
}

// migrateTries is how often a start runs the migrations when a deadlock stops them,
// and migrateRetryWait the wait before the second try (then twice, three times that).
// On 2026-12-23, with four pollers claiming jobs every 5 ms, 4 of 292 starts were stopped
// by one, so five in a row is a fault worth stopping for. Postgres takes about a
// second to see each, so the last error comes within about ten seconds.
const migrateTries = 5

var migrateRetryWait = 200 * time.Millisecond

// migrate runs the migrations (migrateOnce), again when Postgres stopped them for a
// deadlock (known-issues #559).
//
// Why: the migrations run at every start, while the other KYC process is working. Their
// idempotent DDL still takes table locks, in another order than a job claim does
// (ClaimJobFor), and Postgres then stops one of the two with 40P01. A stopped claim is
// polled again by the worker; a stopped start ended the process. F28 took the operator
// tools off this path (OpenPostgres); kyc-api and kyc-worker must stay on it.
//
// Why again is safe: each file is one transaction (one Exec without arguments), so a
// stopped file leaves nothing behind, and every file runs again at every start anyway.
// Only a deadlock is tried again: any other error is a real one, and it ends the start.
func migrate(ctx context.Context, dsn string, p *Postgres) error {
	return retryDeadlock(ctx, func() error { return migrateOnce(ctx, dsn, p) })
}

func retryDeadlock(ctx context.Context, run func() error) error {
	for try := 1; ; try++ {
		err := run()
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "40P01" || try == migrateTries {
			return err
		}
		log.Printf("postgres: the migrations met a deadlock with a running query (try %d of %d): trying again", try, migrateTries)
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(try) * migrateRetryWait):
		}
	}
}

// migrateOnce runs every migration and the map seed under migrationLock, on a
// connection of its own: the lock is a session lock, and closing that connection
// releases it whatever happened (a pool connection would keep it held after an
// error). A second process waits at pg_advisory_lock, then finds the schema there.
func migrateOnce(ctx context.Context, dsn string, p *Postgres) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLock); err != nil {
		return err
	}
	for _, migration := range migrations() {
		if _, err := conn.Exec(ctx, migration); err != nil {
			return err
		}
	}
	if err := p.seedCDCMaps(ctx); err != nil {
		return err
	}
	_, err = conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, migrationLock)
	return err
}

func (p *Postgres) Ping(ctx context.Context) error { return p.pool.Ping(ctx) }
func (p *Postgres) Close()                         { p.pool.Close() }

// Pool exposes the underlying pgx pool so sibling components (e.g. the Broker-API
// key Authenticator, which reads the shared partner_api_keys table) can reuse the
// same connection budget instead of opening a second pool.
func (p *Postgres) Pool() *pgxpool.Pool { return p.pool }

func (p *Postgres) CreateAPIKey(ctx context.Context, k APIKey) (APIKey, error) {
	if k.ID == "" {
		k.ID = NewID()
	}
	if k.Environment == "" {
		k.Environment = "sandbox"
	}
	scopes, err := json.Marshal(k.Scopes)
	if err != nil {
		return APIKey{}, err
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO kyc_api_keys (id, prefix, partner_id, key_hash, label, scopes, environment, is_active,
		                          trading_key_id, trading_key_label, broker_code, partner_ui)
		VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7,TRUE,$8,$9,$10,$11)`,
		k.ID, k.Prefix, k.PartnerID, k.KeyHash, nullify(k.Label), scopes, k.Environment,
		nullify(k.TradingKeyID), nullify(k.TradingKeyLabel), nullify(k.BrokerCode), k.PartnerUI)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "unique") {
			return APIKey{}, ErrConflict
		}
		return APIKey{}, err
	}
	k.IsActive = true
	return k, nil
}

func (p *Postgres) GetAPIKeyByPrefix(ctx context.Context, prefix string) (*APIKey, error) {
	var (
		k         APIKey
		label     *string
		scopesRaw []byte
	)
	err := p.pool.QueryRow(ctx, `
		SELECT id, prefix, partner_id, key_hash, label, scopes, environment, is_active,
		       COALESCE(trading_key_id,''), COALESCE(trading_key_label,''), COALESCE(broker_code,''), partner_ui
		FROM kyc_api_keys WHERE prefix=$1 AND is_active=TRUE LIMIT 1`, prefix).
		Scan(&k.ID, &k.Prefix, &k.PartnerID, &k.KeyHash, &label, &scopesRaw, &k.Environment, &k.IsActive,
			&k.TradingKeyID, &k.TradingKeyLabel, &k.BrokerCode, &k.PartnerUI)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if label != nil {
		k.Label = *label
	}
	if len(scopesRaw) > 0 {
		_ = json.Unmarshal(scopesRaw, &k.Scopes)
	}
	return &k, nil
}

func (p *Postgres) TouchAPIKey(ctx context.Context, id string) {
	_, _ = p.pool.Exec(ctx, `UPDATE kyc_api_keys SET last_used=now() WHERE id=$1`, id)
}

func (p *Postgres) CreateApplication(ctx context.Context, a Application) (Application, error) {
	if a.ID == "" {
		a.ID = NewID()
	}
	if a.Status == "" {
		a.Status = "IN_PROGRESS"
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO kyc_applications (id, tenant, cnic, status, current_page, account_type, broker_code, broker_name,
		                              trading_key_id, trading_key_label, trading_key_at, onboarding_mode)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::text,$10::text, CASE WHEN $9::text IS NULL THEN NULL ELSE now() END, $11::text)
		RETURNING `+appCols,
		a.ID, a.Tenant, a.CNIC, a.Status, nullify(a.CurrentPage), nullify(a.AccountType),
		nullify(a.BrokerCode), nullify(a.BrokerName), nullify(a.TradingKeyID), nullify(a.TradingKeyLabel), nullify(a.OnboardingMode))
	a, err := scanApp(row)
	if isUniqueViolation(err) {
		return Application{}, ErrConflict
	}
	return a, err
}

func (p *Postgres) GetApplicationByCNIC(ctx context.Context, tenant, cnic string) (Application, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT `+appCols+`
		FROM kyc_applications WHERE tenant=$1 AND cnic=$2`, tenant, cnic)
	a, err := scanApp(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Application{}, ErrNotFound
	}
	return a, err
}

func (p *Postgres) ListApplicationsDueForStatusScan(ctx context.Context, statuses []string, olderThan time.Duration, limit int) ([]Application, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx, `
		SELECT `+appCols+`
		FROM kyc_applications
		WHERE status = ANY($1)
		  AND (last_status_scan_at IS NULL OR last_status_scan_at < now() - $2::interval)
		ORDER BY last_status_scan_at NULLS FIRST
		LIMIT $3`, statuses, olderThan.String(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Application
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (p *Postgres) MarkStatusScanned(ctx context.Context, id string, at time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE kyc_applications SET last_status_scan_at=$2 WHERE id=$1`, id, at.UTC())
	return err
}

func (p *Postgres) ClaimStatusCheck(ctx context.Context, id string, now time.Time, every time.Duration) (bool, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE kyc_applications SET last_status_scan_at=$2
		WHERE id=$1 AND status='SUBMITTED'
		  AND (last_status_scan_at IS NULL OR last_status_scan_at < $2::timestamptz - $3 * interval '1 second')
		  AND (cdc_checked_at IS NULL OR cdc_checked_at < $2::timestamptz - $3 * interval '1 second')`,
		id, now.UTC(), every.Seconds())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) SetCredentialLinked(ctx context.Context, tenant, id string, linked bool) error {
	var tag pgconn.CommandTag
	var err error
	if linked {
		tag, err = p.pool.Exec(ctx, `UPDATE kyc_applications SET credential_linked_at=COALESCE(credential_linked_at, now()), updated_at=now()
			WHERE tenant=$1 AND id=$2`, tenant, id)
	} else {
		tag, err = p.pool.Exec(ctx, `UPDATE kyc_applications SET credential_linked_at=NULL, updated_at=now()
			WHERE tenant=$1 AND id=$2`, tenant, id)
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) GetApplication(ctx context.Context, tenant, id string) (Application, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT `+appCols+`
		FROM kyc_applications WHERE id=$1 AND tenant=$2`, id, tenant)
	a, err := scanApp(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Application{}, ErrNotFound
	}
	return a, err
}

func (p *Postgres) ListApplications(ctx context.Context, tenant string, f ApplicationFilter) ([]Application, int, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var total int
	if err := p.pool.QueryRow(ctx,
		`SELECT count(*) FROM kyc_applications WHERE ($1='' OR tenant=$1) AND ($2='' OR status=$2)`,
		tenant, f.Status).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := p.pool.Query(ctx, `
		SELECT `+appCols+`
		FROM kyc_applications
		WHERE ($1='' OR tenant=$1) AND ($2='' OR status=$2)
		ORDER BY updated_at DESC LIMIT $3 OFFSET $4`, tenant, f.Status, limit, f.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Application
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

func (p *Postgres) EnqueueJob(ctx context.Context, j Job) (Job, error) {
	if j.ID == "" {
		j.ID = NewID()
	}
	payload := j.Payload
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback(ctx)
	// Serialize edits with CDC continuation creation. Without the application
	// lock an enqueue snapshot can miss a just-created successor and leave an
	// older payload runnable beside the applicant's newer edit (repair plan 3.3).
	var applicationID string
	if err := tx.QueryRow(ctx, `SELECT id FROM kyc_applications WHERE id=$1 AND tenant=$2 FOR UPDATE`, j.ApplicationID, j.Tenant).Scan(&applicationID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Job{}, ErrNotFound
		}
		return Job{}, err
	}
	row := tx.QueryRow(ctx, `
		INSERT INTO kyc_jobs (id, application_id, tenant, step, status, payload)
		VALUES ($1,$2,$3,$4,'PENDING',$5)
		RETURNING `+jobCols,
		j.ID, j.ApplicationID, j.Tenant, j.Step, payload)
	out, err := scanJob(row)
	if err != nil {
		return Job{}, err
	}
	// Coalesce: supersede any older PENDING/RETRY job for the same (application,
	// step, sub_step, kind) so only this newest snapshot runs (latest-wins; no
	// stale overwrite). See CoalesceKey: a different sub-step is a different job.
	if out.Step != "" {
		if _, err := tx.Exec(ctx, `
			UPDATE kyc_jobs
			SET status='SUPERSEDED', updated_at=now(),
			    last_error=COALESCE(NULLIF(last_error,''),'superseded by a newer submission of this step')
			WHERE application_id=$1 AND step=$2 AND id<>$3 AND status IN ('PENDING','RETRY','WAITING_CDC')
			  AND COALESCE(payload->>'sub_step','')||'|'||COALESCE(payload->>'kind','') = $4`,
			out.ApplicationID, out.Step, out.ID, CoalesceKey(payload)); err != nil {
			return Job{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Job{}, err
	}
	return out, nil
}

// ClaimJob is the durable-queue heart: atomically lease the oldest runnable job
// with FOR UPDATE SKIP LOCKED so many workers never grab the same row.
func (p *Postgres) ClaimJob(ctx context.Context, workerID string) (*Job, error) {
	return p.ClaimJobFor(ctx, workerID, nil)
}

// ClaimJobFor leases the oldest runnable job in the given steps (nil = any).
//
// The application row is locked together with the job (FOR UPDATE OF j, a SKIP
// LOCKED). Without it, two workers claiming concurrently could both pass the
// NOT EXISTS(CLAIMED) check for the same application (neither sees the other's
// uncommitted claim under READ COMMITTED) and run two of its jobs at once — the
// very thing the serial-per-application rule exists to prevent.
func (p *Postgres) ClaimJobFor(ctx context.Context, workerID string, steps []string) (*Job, error) {
	var lane any
	if len(steps) > 0 {
		lane = steps
	}
	row := p.pool.QueryRow(ctx, `
		UPDATE kyc_jobs SET status='CLAIMED', attempts=attempts+1, worker_id=$1, updated_at=now()
		WHERE id = (
			SELECT j.id FROM kyc_jobs j
			JOIN kyc_applications a ON a.id = j.application_id
 JOIN kyc_cdc_identities person ON person.cnic=a.cnic
			WHERE j.status IN ('PENDING','RETRY') AND j.available_at <= now()
			  AND ($2::text[] IS NULL OR j.step = ANY($2::text[]))
			  AND NOT EXISTS (
			      SELECT 1 FROM kyc_jobs c JOIN kyc_applications ca ON ca.id=c.application_id
 WHERE ca.cnic=a.cnic AND c.status='CLAIMED'
			  )
			ORDER BY j.created_at
			FOR UPDATE OF j, a, person SKIP LOCKED
			LIMIT 1
		)
		RETURNING `+jobCols,
		workerID, lane)
	j, err := scanJob(row)
	// A stale statement snapshot may miss another broker's committed claim.
	// The unique identity fence wins; this contender waits for its normal poll.
	var conflict *pgconn.PgError
	if errors.As(err, &conflict) && conflict.Code == "23505" && conflict.ConstraintName == "kyc_jobs_one_claimed_identity" {
		return nil, nil
	}

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func (p *Postgres) CompleteJob(ctx context.Context, id string) error {
	_, err := p.pool.Exec(ctx, `UPDATE kyc_jobs SET status='COMPLETED', updated_at=now() WHERE id=$1`, id)
	return err
}

func (p *Postgres) RenewJobLease(ctx context.Context, id, workerID string, attempt int) (bool, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE kyc_jobs SET updated_at=now()
		WHERE id=$1 AND status='CLAIMED' AND worker_id=$2 AND attempts=$3`, id, workerID, attempt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) CompleteClaimedJob(ctx context.Context, id, workerID string, attempt int) (bool, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE kyc_jobs SET status='COMPLETED', updated_at=now()
		WHERE id=$1 AND status='CLAIMED' AND worker_id=$2 AND attempts=$3`, id, workerID, attempt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) FailClaimedJob(ctx context.Context, id, workerID string, attempt int, errMsg string, terminal bool, retryAfter time.Duration) (bool, error) {
	status := JobRetry
	if terminal {
		status = JobFailed
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE kyc_jobs SET status=$4, last_error=$5, available_at=now()+$6::interval, updated_at=now()
		WHERE id=$1 AND status='CLAIMED' AND worker_id=$2 AND attempts=$3`,
		id, workerID, attempt, status, errMsg, retryAfter.String())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *Postgres) TouchClaimedJob(ctx context.Context, id string) error {
	_, err := p.pool.Exec(ctx,
		`UPDATE kyc_jobs SET updated_at=now() WHERE id=$1 AND status='CLAIMED'`, id)
	return err
}

func (p *Postgres) FailJob(ctx context.Context, id, errMsg string, terminal bool, retryAfter time.Duration) error {
	status := JobRetry
	if terminal {
		status = JobFailed
	}
	_, err := p.pool.Exec(ctx, `
		UPDATE kyc_jobs SET status=$2, last_error=$3, available_at=now()+$4::interval, updated_at=now()
		WHERE id=$1`, id, status, errMsg, retryAfter.String())
	return err
}

func (p *Postgres) RecoverStaleJobs(ctx context.Context, staleAfter time.Duration) (int, error) {
	tag, err := p.pool.Exec(ctx, `
		UPDATE kyc_jobs
		SET status='RETRY', available_at=now(), updated_at=now(),
		    last_error=COALESCE(last_error,'recovered after worker interruption')
		WHERE status='CLAIMED' AND updated_at < now()-$1::interval`, staleAfter.String())
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

func (p *Postgres) ListJobs(ctx context.Context, tenant, applicationID string) ([]Job, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT `+jobCols+`
		FROM kyc_jobs WHERE tenant=$1 AND application_id=$2 ORDER BY created_at`, tenant, applicationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (p *Postgres) GetJob(ctx context.Context, tenant, applicationID, jobID string) (Job, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT `+jobCols+`
		FROM kyc_jobs WHERE id=$1 AND tenant=$2 AND application_id=$3`, jobID, tenant, applicationID)
	j, err := scanJob(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return j, err
}

func (p *Postgres) SetJobResult(ctx context.Context, id, result string) error {
	_, err := p.pool.Exec(ctx, `UPDATE kyc_jobs SET result=$2, updated_at=now() WHERE id=$1`, id, result)
	return err
}

func (p *Postgres) GetLedgerRow(ctx context.Context, tenant, id string) (ledger.Row, error) {
	var r ledger.Row
	var status string
	var d *time.Time
	err := p.pool.QueryRow(ctx, `
		SELECT id, status, scans_today_count, scans_today_date,
		       COALESCE(current_page,''), COALESCE(account_type,''), cnic
		FROM kyc_applications WHERE id=$1 AND tenant=$2`, id, tenant).
		Scan(&r.ApplicationID, &status, &r.ScansTodayCount, &d, &r.CurrentPage, &r.AccountType, &r.CGPUsername)
	if errors.Is(err, pgx.ErrNoRows) {
		return ledger.Row{}, ErrNotFound
	}
	r.Status = ledger.Status(status)
	r.ScansTodayDate = d
	return r, err
}

// ConsumeScan does the check-and-increment in ONE atomic UPDATE: it only bumps
// the count when the app is BIOMETRIC_PENDING and under the cap (resetting the
// counter when the stored date is not today). A returned row => allowed and the
// attempt is already consumed (increment-before-boot). No row => refused; a
// follow-up read builds the precise reason.
func (p *Postgres) ConsumeScan(ctx context.Context, tenant, id string, today time.Time, maxPerDay int) (ledger.ScanDecision, error) {
	d := today.Format("2006-01-02")
	var newCount int
	err := p.pool.QueryRow(ctx, `
		UPDATE kyc_applications
		SET scans_today_count = CASE WHEN scans_today_date = $3::date THEN scans_today_count + 1 ELSE 1 END,
		    scans_today_date  = $3::date,
		    updated_at = now()
		WHERE id=$1 AND tenant=$2
		  AND status='BIOMETRIC_PENDING'
		  AND (scans_today_date IS DISTINCT FROM $3::date OR scans_today_count < $4)
		RETURNING scans_today_count`, id, tenant, d, maxPerDay).Scan(&newCount)
	if err == nil {
		return ledger.ScanDecision{Allowed: true, Reason: "ok", RemainingToday: maxPerDay - newCount}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return ledger.ScanDecision{}, err
	}
	// Refused — read the row to explain why (mirrors ledger.DecideScan reasons).
	row, gErr := p.GetLedgerRow(ctx, tenant, id)
	if gErr != nil {
		return ledger.ScanDecision{}, gErr
	}
	return ledger.DecideScan(row, today, maxPerDay), nil
}

func (p *Postgres) TransitionStatus(ctx context.Context, tenant, id string, to ledger.Status) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var cur string
	err = tx.QueryRow(ctx, `SELECT status FROM kyc_applications WHERE id=$1 AND tenant=$2 FOR UPDATE`, id, tenant).Scan(&cur)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	if !ledger.CanTransition(ledger.Status(cur), to) {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE kyc_applications SET status=$3, updated_at=now() WHERE id=$1 AND tenant=$2`, id, tenant, string(to)); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (p *Postgres) UpdateProgress(ctx context.Context, tenant, id, currentPage string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_applications SET current_page=$3, updated_at=now() WHERE id=$1 AND tenant=$2`, id, tenant, currentPage)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) SetAccountType(ctx context.Context, tenant, id, accountType string) error {
	if accountType == "" {
		return nil
	}
	tag, err := p.pool.Exec(ctx,
		`UPDATE kyc_applications SET account_type=$3, updated_at=now() WHERE id=$1 AND tenant=$2`,
		id, tenant, accountType)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) GetPortalFacts(ctx context.Context, tenant, id string) (json.RawMessage, error) {
	var raw []byte
	err := p.pool.QueryRow(ctx,
		`SELECT COALESCE(portal_facts,'{}'::jsonb) FROM kyc_applications WHERE id=$1 AND tenant=$2`,
		id, tenant).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return json.RawMessage(`{}`), nil
	}
	return json.RawMessage(raw), nil
}

func (p *Postgres) MergeAndStorePortalFacts(ctx context.Context, tenant, id string, incoming map[string]any) (json.RawMessage, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var raw []byte
	err = tx.QueryRow(ctx,
		`SELECT COALESCE(portal_facts,'{}'::jsonb) FROM kyc_applications WHERE id=$1 AND tenant=$2 FOR UPDATE`,
		id, tenant).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	merged := MergePortalFacts(FactsFromJSON(json.RawMessage(raw)), incoming)
	out := FactsToJSON(merged)
	tag, err := tx.Exec(ctx,
		`UPDATE kyc_applications SET portal_facts=$3::jsonb, updated_at=now() WHERE id=$1 AND tenant=$2`,
		id, tenant, []byte(out))
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

type scanner interface {
	Scan(dest ...any) error
}

// appCols is the SELECT/RETURNING column list scanApp consumes, in order.
const appCols = `id, tenant, cnic, status, COALESCE(current_page,''), COALESCE(account_type,''),
	          COALESCE(last_error,''), scans_today_count, scans_today_date, last_status_scan_at,
	          credential_linked_at, COALESCE(broker_code,''), COALESCE(broker_name,''),
	          COALESCE(cdc_status,''), COALESCE(cdc_reference,''), discrepancies, cdc_checked_at,
	          last_activity_at, created_at, updated_at,
	          COALESCE(trading_key_id,''), COALESCE(trading_key_label,''), trading_key_at,
	          COALESCE(broker_request_status,''), COALESCE(broker_request_remarks,''),
	          COALESCE(broker_request_status_date,''), COALESCE(broker_request_reference,''), broker_request_checked_at,
	          COALESCE(cdc_remarks,''), COALESCE(cdc_status_date,''), COALESCE(onboarding_mode,'')`

func scanApp(r scanner) (Application, error) {
	var a Application
	var d, scanned, linked *time.Time
	var disc []byte
	err := r.Scan(&a.ID, &a.Tenant, &a.CNIC, &a.Status, &a.CurrentPage, &a.AccountType,
		&a.LastError, &a.ScansTodayCount, &d, &scanned, &linked, &a.BrokerCode, &a.BrokerName,
		&a.CDCStatus, &a.CDCReference, &disc, &a.CDCCheckedAt, &a.LastActivityAt, &a.CreatedAt, &a.UpdatedAt,
		&a.TradingKeyID, &a.TradingKeyLabel, &a.TradingKeyAt,
		&a.BrokerRequestStatus, &a.BrokerRequestRemarks, &a.BrokerRequestStatusDate, &a.BrokerRequestReference, &a.BrokerRequestCheckedAt,
		&a.CDCRemarks, &a.CDCStatusDate, &a.OnboardingMode)
	if len(disc) > 0 {
		a.Discrepancies = disc
	}
	// CDC's words as a person reads them, also where an older reader saved its HTML
	// codes (cdcWords); every comparison with a new reading then sees the same words.
	a.CDCStatus, a.CDCRemarks = cdcWords(a.CDCStatus), cdcWords(a.CDCRemarks)
	a.BrokerRequestStatus, a.BrokerRequestRemarks = cdcWords(a.BrokerRequestStatus), cdcWords(a.BrokerRequestRemarks)
	a.ScansTodayDate = d
	a.LastStatusScanAt = scanned
	a.CredentialLinkedAt = linked
	return a, err
}

// isUniqueViolation reports a Postgres 23505 (unique_violation).
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func scanJob(r scanner) (Job, error) {
	var j Job
	var payload string
	err := r.Scan(&j.ID, &j.ApplicationID, &j.Tenant, &j.Step, &j.Status, &j.Attempts,
		&j.WorkerID, &j.LastError, &j.Result, &j.AvailableAt, &j.CreatedAt, &j.UpdatedAt, &payload, &j.CDCMapVersion, &j.CDCWaitPage, &j.CDCContinuationOf)
	j.Payload = []byte(payload)
	return j, err
}

// jobCols is the SELECT/RETURNING column list scanJob consumes, in order. It
// must include payload: the worker runs each job from the claimed row, and a
// job without its payload fails ("missing sub_step in payload").
const jobCols = `id, application_id, tenant, step, status, attempts,
	          COALESCE(worker_id,''), COALESCE(last_error,''), COALESCE(result,''), available_at, created_at, updated_at,
	          COALESCE(payload::text,'{}'), cdc_map_version, cdc_wait_page, cdc_continuation_of`

func nullify(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (p *Postgres) GetApplicationByBroker(ctx context.Context, tenant, cnic, broker string) (Application, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+appCols+` FROM kyc_applications WHERE tenant=$1 AND cnic=$2 AND COALESCE(NULLIF(broker_code,''),'00208')=$3`, tenant, cnic, broker)
	a, err := scanApp(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Application{}, ErrNotFound
	}
	return a, err
}
