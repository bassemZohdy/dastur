package studio

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // the PostgreSQL driver
)

// migrations are applied in order, once each. Never edit one that has
// shipped; add a new one.
var migrations = []string{
	`CREATE TABLE dastur_drafts (
		policy_id        text PRIMARY KEY,
		revision         integer NOT NULL,
		based_on_version integer NOT NULL DEFAULT 0,
		document         text NOT NULL,
		valid            boolean NOT NULL,
		updated_at       timestamptz NOT NULL
	);
	CREATE TABLE dastur_versions (
		policy_id    text NOT NULL,
		version      integer NOT NULL CHECK (version > 0),
		document     text NOT NULL,
		published_at timestamptz NOT NULL,
		bundle_hash  text NOT NULL,
		PRIMARY KEY (policy_id, version)
	);
	CREATE TABLE dastur_bundles (
		seq        bigserial PRIMARY KEY,
		hash       text NOT NULL,
		content    bytea NOT NULL,
		created_at timestamptz NOT NULL
	);
	CREATE FUNCTION dastur_versions_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		RAISE EXCEPTION 'published policy versions are immutable';
	END $$;
	CREATE TRIGGER dastur_versions_no_change BEFORE UPDATE OR DELETE ON dastur_versions
		FOR EACH ROW EXECUTE FUNCTION dastur_versions_immutable();`,
	`CREATE TABLE dastur_tests (
		policy_id  text PRIMARY KEY,
		document   text NOT NULL,
		updated_at timestamptz NOT NULL DEFAULT now()
	);`,
	`CREATE TABLE dastur_audit (
		seq       bigserial PRIMARY KEY,
		at        timestamptz NOT NULL,
		actor     text NOT NULL,
		action    text NOT NULL,
		policy_id text NOT NULL,
		details   text NOT NULL
	);
	CREATE INDEX dastur_audit_policy ON dastur_audit (policy_id, seq);
	CREATE FUNCTION dastur_audit_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		RAISE EXCEPTION 'audit entries are immutable';
	END $$;
	CREATE TRIGGER dastur_audit_no_change BEFORE UPDATE OR DELETE ON dastur_audit
		FOR EACH ROW EXECUTE FUNCTION dastur_audit_immutable();`,
	// Environments (ADR-020). Bundles built before environments existed
	// keep an empty environment and are never served again: Studio
	// deploys the latest versions into its first environment at the next
	// start and builds that environment's bundle.
	`ALTER TABLE dastur_bundles ADD COLUMN environment text NOT NULL DEFAULT '';
	CREATE INDEX dastur_bundles_environment ON dastur_bundles (environment, seq);
	CREATE TABLE dastur_deployments (
		seq         bigserial PRIMARY KEY,
		environment text NOT NULL,
		policy_id   text NOT NULL,
		version     integer NOT NULL,
		at          timestamptz NOT NULL,
		FOREIGN KEY (policy_id, version) REFERENCES dastur_versions (policy_id, version)
	);
	CREATE INDEX dastur_deployments_lookup ON dastur_deployments (environment, policy_id, seq);
	CREATE FUNCTION dastur_deployments_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		RAISE EXCEPTION 'deployments are immutable';
	END $$;
	CREATE TRIGGER dastur_deployments_no_change BEFORE UPDATE OR DELETE ON dastur_deployments
		FOR EACH ROW EXECUTE FUNCTION dastur_deployments_immutable();
	CREATE TABLE dastur_profiles (
		profile_id text PRIMARY KEY,
		document   text NOT NULL,
		updated_at timestamptz NOT NULL DEFAULT now()
	);`,
	// The fleet (ADR-021): the last report of every runtime instance.
	`CREATE TABLE dastur_runtimes (
		instance_id  text PRIMARY KEY,
		environment  text NOT NULL,
		bundle       text NOT NULL,
		last_error   text NOT NULL,
		push         text NOT NULL,
		started_at   timestamptz,
		poll_seconds integer NOT NULL,
		last_seen    timestamptz NOT NULL
	);`,
	// Reviews (ADR-025). A review changes once, from pending to its
	// outcome; the audit log keeps the steps.
	`CREATE TABLE dastur_reviews (
		id        bigserial PRIMARY KEY,
		policy_id text NOT NULL,
		status    text NOT NULL,
		document  text NOT NULL
	);
	CREATE INDEX dastur_reviews_policy ON dastur_reviews (policy_id, id);
	CREATE INDEX dastur_reviews_status ON dastur_reviews (status, id);`,
	// The decision store (ADR-026): one row per decision record, removed
	// when older than the retention.
	`CREATE TABLE dastur_decisions (
		id          text PRIMARY KEY,
		time        timestamptz NOT NULL,
		received_at timestamptz NOT NULL,
		environment text NOT NULL,
		runtime     text NOT NULL,
		policy_id   text NOT NULL,
		version     integer NOT NULL,
		status      text NOT NULL,
		outcome     text NOT NULL,
		mode        text NOT NULL,
		shadow      boolean NOT NULL,
		differs     boolean NOT NULL,
		interface   text NOT NULL,
		caller      text NOT NULL,
		latency_us  bigint NOT NULL,
		document    text NOT NULL
	);
	CREATE INDEX dastur_decisions_time ON dastur_decisions (time DESC, id DESC);
	CREATE INDEX dastur_decisions_policy ON dastur_decisions (policy_id, time DESC, id DESC);`,
	// Gradual rollout and rollback (ADR-027). A rollback can take a policy
	// out of an environment again: a deployment that says so. The rollout
	// in progress of an environment is one row, replaced and removed.
	`ALTER TABLE dastur_deployments ADD COLUMN removed boolean NOT NULL DEFAULT false;
	CREATE INDEX dastur_bundles_hash ON dastur_bundles (environment, hash);
	CREATE TABLE dastur_rollouts (
		environment text PRIMARY KEY,
		document    text NOT NULL
	);`,
	// Shared outcome types (FR-1.9, ADR-028).
	`CREATE TABLE dastur_outcome_types (
		name       text PRIMARY KEY,
		document   text NOT NULL,
		updated_at timestamptz NOT NULL DEFAULT now()
	);`,
	// Overrides (FR-5.6, ADR-040): a note on a stored decision, removed
	// with it.
	`CREATE TABLE dastur_overrides (
		decision_id   text PRIMARY KEY,
		decision_time timestamptz NOT NULL,
		policy_id     text NOT NULL,
		environment   text NOT NULL,
		document      text NOT NULL
	);
	CREATE INDEX dastur_overrides_policy ON dastur_overrides (policy_id, decision_time DESC, decision_id DESC);`,
	// Saved test cases belong to a version (ADR-041): the draft has its
	// own, and a published version keeps the ones it was published with.
	// What was saved for a policy so far goes to its draft and its latest
	// version; older versions never had cases of their own.
	`ALTER TABLE dastur_drafts ADD COLUMN tests text;
	ALTER TABLE dastur_versions ADD COLUMN tests text;
	UPDATE dastur_drafts d SET tests = t.document FROM dastur_tests t WHERE t.policy_id = d.policy_id;
	ALTER TABLE dastur_versions DISABLE TRIGGER dastur_versions_no_change;
	UPDATE dastur_versions v SET tests = t.document FROM dastur_tests t
		WHERE t.policy_id = v.policy_id AND v.version = (SELECT MAX(version) FROM dastur_versions m WHERE m.policy_id = v.policy_id);
	ALTER TABLE dastur_versions ENABLE TRIGGER dastur_versions_no_change;
	DROP TABLE dastur_tests;`,
	// Retired policies (ADR-038): a flag; versions, drafts and audit stay.
	`CREATE TABLE dastur_retired (
		policy_id  text PRIMARY KEY,
		retired_at timestamptz NOT NULL DEFAULT now()
	);`,
	// Settings Studio keeps about itself (the review state of the last
	// start, FEAT-010.2).
	`CREATE TABLE dastur_settings (
		name  text PRIMARY KEY,
		value text NOT NULL
	);`,
	// What an instance's adapters answer, as it reported it (JSON).
	`ALTER TABLE dastur_runtimes ADD COLUMN adapters text NOT NULL DEFAULT '';`,
	// Model declarations (FEAT-021.8): one row for each version of each
	// model; a version is never changed.
	`CREATE TABLE dastur_models (
		name       text NOT NULL,
		version    integer NOT NULL,
		document   text NOT NULL,
		created_at timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY (name, version)
	);`,
	// The health of an instance's models, as it reported it (JSON).
	`ALTER TABLE dastur_runtimes ADD COLUMN models text NOT NULL DEFAULT '';`,
	// Who wrote a version of a model declaration. It was first added by
	// editing the migration above after it had shipped, which a database that
	// already had it never saw.
	`ALTER TABLE dastur_models ADD COLUMN author text NOT NULL DEFAULT '';`,
	// A fleet record is known by its environment and its instance id
	// (FEAT-025): with the id alone, a report of one environment replaced
	// the record of an instance of another that has the same id.
	`ALTER TABLE dastur_runtimes DROP CONSTRAINT dastur_runtimes_pkey;
	ALTER TABLE dastur_runtimes ADD PRIMARY KEY (environment, instance_id);
	CREATE INDEX dastur_runtimes_oldest ON dastur_runtimes (environment, last_seen, instance_id);`,
}

// advisoryLock serializes migrations and updates across Studio instances.
const advisoryLock = 7718230142

// PostgresStore is the PostgreSQL adapter of the Registry port (ADR-012).
type PostgresStore struct{ db *sql.DB }

// OpenPostgres connects, applies pending migrations and returns the store.
func OpenPostgres(ctx context.Context, url string, maxConns int) (*PostgresStore, error) {
	db, err := sql.Open("pgx", url)
	if err != nil {
		return nil, fmt.Errorf("registry: %w", err)
	}
	if maxConns > 0 {
		db.SetMaxOpenConns(maxConns)
	}
	db.SetConnMaxIdleTime(5 * time.Minute)
	s := &PostgresStore{db: db}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("registry: %w", err)
	}
	return s, nil
}

func (s *PostgresStore) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, advisoryLock); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS dastur_schema_migrations (version integer PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	var done int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM dastur_schema_migrations`).Scan(&done); err != nil {
		return err
	}
	if done > len(migrations) {
		return fmt.Errorf("the database is at schema version %d, this build knows %d; use a newer build", done, len(migrations))
	}
	for i := done; i < len(migrations); i++ {
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO dastur_schema_migrations (version) VALUES ($1)`, i+1); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *PostgresStore) Close() error { return s.db.Close() }

func (s *PostgresStore) View(ctx context.Context, fn func(Tx) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(&pgTx{ctx: ctx, tx: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) Update(ctx context.Context, fn func(Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// One writer at a time, across instances. Writes are rare (a save or a
	// publish by a person), so a single lock is the simplest correct choice.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, advisoryLock); err != nil {
		return err
	}
	if err := fn(&pgTx{ctx: ctx, tx: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) ReportRuntime(ctx context.Context, r RuntimeStatus) error {
	var started any
	if !r.StartedAt.IsZero() {
		started = r.StartedAt
	}
	// A full environment gives the place of its own oldest record to a new
	// instance; the records of other environments are never counted or
	// removed. Two reports at once can leave an environment one over the
	// bound for a moment; its next new instance brings it back.
	if _, err := s.db.ExecContext(ctx, `DELETE FROM dastur_runtimes WHERE environment = $1 AND instance_id IN (
			SELECT instance_id FROM dastur_runtimes WHERE environment = $1 ORDER BY last_seen, instance_id
			LIMIT greatest((SELECT count(*) FROM dastur_runtimes WHERE environment = $1) - $3 + 1, 0))
		AND NOT EXISTS (SELECT 1 FROM dastur_runtimes WHERE environment = $1 AND instance_id = $2)`, r.Environment, r.ID, MaxRuntimes); err != nil {
		return err
	}
	adapters := ""
	if len(r.Adapters) > 0 {
		b, _ := json.Marshal(r.Adapters)
		adapters = string(b)
	}
	models := ""
	if len(r.Models) > 0 {
		b, _ := json.Marshal(r.Models)
		models = string(b)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO dastur_runtimes (instance_id, environment, bundle, last_error, push, started_at, poll_seconds, last_seen, adapters, models)
		VALUES ($1, $2, $3, $4, $5, $6::timestamptz, $7, $8, $9, $10)
		ON CONFLICT (environment, instance_id) DO UPDATE SET bundle = EXCLUDED.bundle, last_error = EXCLUDED.last_error,
			push = EXCLUDED.push, started_at = EXCLUDED.started_at, poll_seconds = EXCLUDED.poll_seconds, last_seen = EXCLUDED.last_seen, adapters = EXCLUDED.adapters, models = EXCLUDED.models`,
		r.ID, r.Environment, r.Bundle, r.LastError, r.Push, started, r.PollSeconds, r.LastSeen, adapters, models)
	return err
}

const decisionColumns = `id, time, environment, runtime, policy_id, version, status, outcome, mode, shadow, differs, interface, caller, latency_us`

func scanDecision(row interface{ Scan(...any) error }, d *DecisionSummary, more ...any) error {
	err := row.Scan(append([]any{&d.ID, &d.Time, &d.Environment, &d.Runtime, &d.Policy, &d.Version, &d.Status, &d.Outcome, &d.Mode, &d.Shadow, &d.Differs, &d.Interface, &d.Caller, &d.LatencyMicros}, more...)...)
	d.Time = d.Time.UTC()
	return err
}

func (s *PostgresStore) AddDecisions(ctx context.Context, records []StoredDecision) (int, error) {
	if len(records) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO dastur_decisions (`+decisionColumns+`, received_at, document)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16) ON CONFLICT (id) DO NOTHING`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	added := 0
	for _, d := range records {
		res, err := stmt.ExecContext(ctx, d.ID, d.Time, d.Environment, d.Runtime, d.Policy, d.Version, d.Status, d.Outcome, d.Mode, d.Shadow, d.Differs,
			d.Interface, d.Caller, d.LatencyMicros, d.ReceivedAt, string(d.Record))
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		added += int(n)
	}
	return added, tx.Commit()
}

func (s *PostgresStore) Decisions(ctx context.Context, f DecisionFilter) ([]DecisionSummary, error) {
	records, err := s.decisions(ctx, f, false)
	out := make([]DecisionSummary, len(records))
	for i := range records {
		out[i] = records[i].DecisionSummary
	}
	return out, err
}

func (s *PostgresStore) DecisionRecords(ctx context.Context, f DecisionFilter) ([]StoredDecision, error) {
	return s.decisions(ctx, f, true)
}

func (s *PostgresStore) decisions(ctx context.Context, f DecisionFilter, records bool) ([]StoredDecision, error) {
	where, args := []string{"true"}, []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if f.Policy != "" {
		add("policy_id = ?", f.Policy)
	}
	if f.Environment != "" {
		add("environment = ?", f.Environment)
	}
	if f.Status != "" {
		add("status = ?", f.Status)
	}
	if f.Outcome != "" {
		add("outcome = ?", f.Outcome)
	}
	if f.Shadow != nil {
		add("shadow = ?", *f.Shadow)
	}
	if f.Differs {
		where = append(where, "differs")
	}
	if !f.From.IsZero() {
		add("time >= ?", f.From)
	}
	if !f.To.IsZero() {
		add("time < ?", f.To)
	}
	if f.Before != "" {
		add("(time, id) < (SELECT time, id FROM dastur_decisions WHERE id = ?)", f.Before)
	}
	args = append(args, f.Limit)
	columns := decisionColumns + `, received_at, ''`
	if records {
		columns = decisionColumns + `, received_at, document`
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM dastur_decisions WHERE `+strings.Join(where, " AND ")+
		` ORDER BY time DESC, id DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StoredDecision{}
	for rows.Next() {
		var d StoredDecision
		var doc string
		if err := scanDecision(rows, &d.DecisionSummary, &d.ReceivedAt, &doc); err != nil {
			return nil, err
		}
		if records {
			d.ReceivedAt, d.Record = d.ReceivedAt.UTC(), json.RawMessage(doc)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *PostgresStore) Decision(ctx context.Context, id string) (*StoredDecision, error) {
	var d StoredDecision
	var doc string
	err := scanDecision(s.db.QueryRowContext(ctx, `SELECT `+decisionColumns+`, received_at, document FROM dastur_decisions WHERE id = $1`, id), &d.DecisionSummary, &d.ReceivedAt, &doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.ReceivedAt, d.Record = d.ReceivedAt.UTC(), json.RawMessage(doc)
	return &d, nil
}

func (s *PostgresStore) PurgeDecisions(ctx context.Context, before time.Time) (int, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM dastur_decisions WHERE time < $1`, before)
	if err != nil {
		return 0, err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM dastur_overrides WHERE decision_time < $1`, before); err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// PutOverride writes the override of its decision, in the transaction.
func (t *pgTx) PutOverride(o Override) error {
	doc, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO dastur_overrides (decision_id, decision_time, policy_id, environment, document) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (decision_id) DO UPDATE SET decision_time = EXCLUDED.decision_time, policy_id = EXCLUDED.policy_id, environment = EXCLUDED.environment, document = EXCLUDED.document`,
		o.Decision, o.DecisionTime, o.Policy, o.Environment, string(doc))
	return err
}

// DeleteOverride removes the override of a decision, in the transaction,
// and reports whether there was one.
func (t *pgTx) DeleteOverride(decision string) (bool, error) {
	res, err := t.tx.ExecContext(t.ctx, `DELETE FROM dastur_overrides WHERE decision_id = $1`, decision)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (t *pgTx) Override(decision string) (*Override, error) {
	return findOverride(t.ctx, t.tx, decision)
}

func (s *PostgresStore) Override(ctx context.Context, decision string) (*Override, error) {
	return findOverride(ctx, s.db, decision)
}

// rowQuerier is what a database handle and a transaction have in common.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// findOverride reads the override of a decision: nil when there is none.
func findOverride(ctx context.Context, q rowQuerier, decision string) (*Override, error) {
	var doc string
	err := q.QueryRowContext(ctx, `SELECT document FROM dastur_overrides WHERE decision_id = $1`, decision).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var o Override
	return &o, json.Unmarshal([]byte(doc), &o)
}

func (s *PostgresStore) Overrides(ctx context.Context, f OverrideFilter) ([]Override, error) {
	where, args := []string{"true"}, []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if f.Policy != "" {
		add("policy_id = ?", f.Policy)
	}
	if f.Environment != "" {
		add("environment = ?", f.Environment)
	}
	if !f.From.IsZero() {
		add("decision_time >= ?", f.From)
	}
	if !f.To.IsZero() {
		add("decision_time < ?", f.To)
	}
	query := `SELECT document FROM dastur_overrides WHERE ` + strings.Join(where, " AND ") + ` ORDER BY decision_time DESC, decision_id DESC`
	if f.Limit > 0 {
		args = append(args, f.Limit)
		query += ` LIMIT $` + strconv.Itoa(len(args))
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Override{}
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		var o Override
		if err := json.Unmarshal([]byte(doc), &o); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *PostgresStore) Runtimes(ctx context.Context) ([]RuntimeStatus, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT instance_id, environment, bundle, last_error, push, started_at, poll_seconds, last_seen, adapters, models FROM dastur_runtimes ORDER BY instance_id, environment`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RuntimeStatus{}
	for rows.Next() {
		var r RuntimeStatus
		var started sql.NullTime
		var adapters, models string
		if err := rows.Scan(&r.ID, &r.Environment, &r.Bundle, &r.LastError, &r.Push, &started, &r.PollSeconds, &r.LastSeen, &adapters, &models); err != nil {
			return nil, err
		}
		if adapters != "" {
			json.Unmarshal([]byte(adapters), &r.Adapters)
		}
		if models != "" {
			json.Unmarshal([]byte(models), &r.Models)
		}
		if started.Valid {
			r.StartedAt = started.Time.UTC()
		}
		r.LastSeen = r.LastSeen.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ForgetRuntimes(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM dastur_runtimes WHERE last_seen < $1`, before)
	return err
}

type pgTx struct {
	ctx context.Context
	tx  *sql.Tx
}

func (t *pgTx) PolicyIDs() ([]string, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT policy_id FROM dastur_drafts UNION SELECT policy_id FROM dastur_versions ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (t *pgTx) Draft(id string) (*Draft, error) {
	d := Draft{PolicyID: id}
	var doc string
	var tests sql.NullString
	err := t.tx.QueryRowContext(t.ctx, `SELECT revision, based_on_version, document, tests, valid, updated_at FROM dastur_drafts WHERE policy_id = $1`, id).
		Scan(&d.Revision, &d.BasedOnVersion, &doc, &tests, &d.Valid, &d.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.Document, d.UpdatedAt = []byte(doc), d.UpdatedAt.UTC()
	d.Tests = rawOrNil(tests)
	return &d, nil
}

func (t *pgTx) PutDraft(d Draft) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO dastur_drafts (policy_id, revision, based_on_version, document, tests, valid, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (policy_id) DO UPDATE SET revision = EXCLUDED.revision, based_on_version = EXCLUDED.based_on_version, document = EXCLUDED.document, tests = EXCLUDED.tests, valid = EXCLUDED.valid, updated_at = EXCLUDED.updated_at`,
		d.PolicyID, d.Revision, d.BasedOnVersion, string(d.Document), nullString(d.Tests), d.Valid, d.UpdatedAt)
	return err
}

func (t *pgTx) DeleteDraft(id string) error {
	_, err := t.tx.ExecContext(t.ctx, `DELETE FROM dastur_drafts WHERE policy_id = $1`, id)
	return err
}

func (t *pgTx) scanVersions(query string, args ...any) ([]Version, error) {
	rows, err := t.tx.QueryContext(t.ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Version
	for rows.Next() {
		var v Version
		var doc string
		var tests sql.NullString
		if err := rows.Scan(&v.PolicyID, &v.Version, &doc, &v.PublishedAt, &v.BundleHash, &tests); err != nil {
			return nil, err
		}
		v.Document, v.PublishedAt, v.Tests = []byte(doc), v.PublishedAt.UTC(), rawOrNil(tests)
		out = append(out, v)
	}
	return out, rows.Err()
}

const versionColumns = `policy_id, version, document, published_at, bundle_hash, tests`

func (t *pgTx) Versions(id string) ([]Version, error) {
	return t.scanVersions(`SELECT `+versionColumns+` FROM dastur_versions WHERE policy_id = $1 ORDER BY version DESC`, id)
}

func (t *pgTx) Version(id string, version int) (*Version, error) {
	vs, err := t.scanVersions(`SELECT `+versionColumns+` FROM dastur_versions WHERE policy_id = $1 AND version = $2`, id, version)
	if err != nil || len(vs) == 0 {
		return nil, err
	}
	return &vs[0], nil
}

func (t *pgTx) LatestVersions() ([]Version, error) {
	return t.scanVersions(`SELECT DISTINCT ON (policy_id) ` + versionColumns + ` FROM dastur_versions ORDER BY policy_id, version DESC`)
}

func (t *pgTx) AddVersion(v Version) error {
	var max int
	if err := t.tx.QueryRowContext(t.ctx, `SELECT COALESCE(MAX(version), 0) FROM dastur_versions WHERE policy_id = $1`, v.PolicyID).Scan(&max); err != nil {
		return err
	}
	if v.Version <= max {
		return ErrImmutable
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO dastur_versions (`+versionColumns+`) VALUES ($1, $2, $3, $4, $5, $6)`,
		v.PolicyID, v.Version, string(v.Document), v.PublishedAt, v.BundleHash, nullString(v.Tests))
	return err
}

func (t *pgTx) PutBundle(b Bundle) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO dastur_bundles (environment, hash, content, created_at) VALUES ($1, $2, $3, $4)`, b.Environment, b.Hash, b.Raw, b.CreatedAt)
	return err
}

func nullString(raw json.RawMessage) sql.NullString {
	return sql.NullString{String: string(raw), Valid: raw != nil}
}

func rawOrNil(s sql.NullString) json.RawMessage {
	if !s.Valid {
		return nil
	}
	return json.RawMessage(s.String)
}

func (t *pgTx) AddAudit(e AuditEntry) error {
	details, err := json.Marshal(e.Details)
	if err != nil {
		return err
	}
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO dastur_audit (at, actor, action, policy_id, details) VALUES ($1, $2, $3, $4, $5)`,
		e.Time, e.Actor, e.Action, e.PolicyID, string(details))
	return err
}

func (t *pgTx) Audit(policyID string, before int64, limit int) ([]AuditEntry, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT seq, at, actor, action, policy_id, details FROM dastur_audit
		WHERE ($1 = '' OR policy_id = $1) AND ($2 <= 0 OR seq < $2) ORDER BY seq DESC LIMIT $3`, policyID, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var details string
		if err := rows.Scan(&e.Seq, &e.Time, &e.Actor, &e.Action, &e.PolicyID, &details); err != nil {
			return nil, err
		}
		e.Time = e.Time.UTC()
		if err := json.Unmarshal([]byte(details), &e.Details); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (t *pgTx) CurrentBundle(environment string) (*Bundle, error) {
	b := Bundle{Environment: environment}
	err := t.tx.QueryRowContext(t.ctx, `SELECT hash, content, created_at FROM dastur_bundles WHERE environment = $1 ORDER BY seq DESC LIMIT 1`, environment).Scan(&b.Hash, &b.Raw, &b.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b.CreatedAt = b.CreatedAt.UTC()
	return &b, nil
}

func (t *pgTx) BundleHash(environment string) (string, error) {
	var hash string
	err := t.tx.QueryRowContext(t.ctx, `SELECT hash FROM dastur_bundles WHERE environment = $1 ORDER BY seq DESC LIMIT 1`, environment).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return hash, err
}

func (t *pgTx) AddDeployment(d Deployment) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO dastur_deployments (environment, policy_id, version, at, removed) VALUES ($1, $2, $3, $4, $5)`, d.Environment, d.PolicyID, d.Version, d.At, d.Removed)
	return err
}

func (t *pgTx) LastDeployment(environment string) (*Deployment, error) {
	d := Deployment{Environment: environment}
	err := t.tx.QueryRowContext(t.ctx, `SELECT policy_id, version, at, removed FROM dastur_deployments WHERE environment = $1 ORDER BY seq DESC LIMIT 1`, environment).Scan(&d.PolicyID, &d.Version, &d.At, &d.Removed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.At = d.At.UTC()
	return &d, nil
}

func (t *pgTx) Bundle(environment, hash string) (*Bundle, error) {
	b := Bundle{Environment: environment, Hash: hash}
	err := t.tx.QueryRowContext(t.ctx, `SELECT content, created_at FROM dastur_bundles WHERE environment = $1 AND hash = $2 ORDER BY seq DESC LIMIT 1`, environment, hash).Scan(&b.Raw, &b.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b.CreatedAt = b.CreatedAt.UTC()
	return &b, nil
}

func (t *pgTx) Rollout(environment string) (*Rollout, error) {
	var doc string
	err := t.tx.QueryRowContext(t.ctx, `SELECT document FROM dastur_rollouts WHERE environment = $1`, environment).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Rollout
	if err := json.Unmarshal([]byte(doc), &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func (t *pgTx) PutRollout(r Rollout) error {
	doc, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO dastur_rollouts (environment, document) VALUES ($1, $2)
		ON CONFLICT (environment) DO UPDATE SET document = EXCLUDED.document`, r.Environment, string(doc))
	return err
}

func (t *pgTx) DeleteRollout(environment string) error {
	_, err := t.tx.ExecContext(t.ctx, `DELETE FROM dastur_rollouts WHERE environment = $1`, environment)
	return err
}

func (t *pgTx) Active(environment string) (map[string]int, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT policy_id, version FROM (
			SELECT DISTINCT ON (policy_id) policy_id, version, removed FROM dastur_deployments
			WHERE environment = $1 ORDER BY policy_id, seq DESC) latest
		WHERE NOT removed`, environment)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var v int
		if err := rows.Scan(&id, &v); err != nil {
			return nil, err
		}
		out[id] = v
	}
	return out, rows.Err()
}

func (t *pgTx) Deployed(environment, id string, version int) (bool, error) {
	var found bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS (SELECT 1 FROM dastur_deployments WHERE environment = $1 AND policy_id = $2 AND version = $3 AND NOT removed)`, environment, id, version).Scan(&found)
	return found, err
}

func (t *pgTx) Reached(environment, id string) (bool, error) {
	var reached bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS (SELECT 1 FROM dastur_deployments WHERE environment = $1 AND policy_id = $2 AND NOT removed)`, environment, id).Scan(&reached)
	return reached, err
}

func (t *pgTx) History(environment, id string) ([]int, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT version, removed FROM dastur_deployments
		WHERE environment = $1 AND policy_id = $2 ORDER BY seq DESC`, environment, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var v int
		var removed bool
		if err := rows.Scan(&v, &removed); err != nil {
			return nil, err
		}
		if removed {
			break
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (t *pgTx) AddReview(r Review) (int64, error) {
	var id int64
	if err := t.tx.QueryRowContext(t.ctx, `INSERT INTO dastur_reviews (policy_id, status, document) VALUES ($1, $2, '') RETURNING id`, r.PolicyID, r.Status).Scan(&id); err != nil {
		return 0, err
	}
	r.ID = id
	return id, t.UpdateReview(r)
}

func (t *pgTx) UpdateReview(r Review) error {
	doc, err := json.Marshal(r)
	if err != nil {
		return err
	}
	res, err := t.tx.ExecContext(t.ctx, `UPDATE dastur_reviews SET status = $2, document = $3 WHERE id = $1`, r.ID, r.Status, string(doc))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("review %d does not exist", r.ID)
	}
	return nil
}

func (t *pgTx) Review(id int64) (*Review, error) {
	var doc string
	err := t.tx.QueryRowContext(t.ctx, `SELECT document FROM dastur_reviews WHERE id = $1`, id).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Review
	if err := json.Unmarshal([]byte(doc), &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func (t *pgTx) Reviews(policyID, status string, limit int) ([]Review, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT document FROM dastur_reviews
		WHERE ($1 = '' OR policy_id = $1) AND ($2 = '' OR status = $2) ORDER BY id DESC LIMIT $3`, policyID, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Review{}
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		var r Review
		if err := json.Unmarshal([]byte(doc), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (t *pgTx) AnyDeployment() (bool, error) {
	var found bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS (SELECT 1 FROM dastur_deployments)`).Scan(&found)
	return found, err
}

func (t *pgTx) Profiles() (map[string]json.RawMessage, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT profile_id, document FROM dastur_profiles`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var id, doc string
		if err := rows.Scan(&id, &doc); err != nil {
			return nil, err
		}
		out[id] = json.RawMessage(doc)
	}
	return out, rows.Err()
}

func (t *pgTx) PutProfile(id string, doc json.RawMessage) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO dastur_profiles (profile_id, document, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (profile_id) DO UPDATE SET document = EXCLUDED.document, updated_at = EXCLUDED.updated_at`, id, string(doc))
	return err
}

func (t *pgTx) DeleteProfile(id string) error {
	_, err := t.tx.ExecContext(t.ctx, `DELETE FROM dastur_profiles WHERE profile_id = $1`, id)
	return err
}

func (t *pgTx) Setting(name string) (string, bool, error) {
	var v string
	err := t.tx.QueryRowContext(t.ctx, `SELECT value FROM dastur_settings WHERE name = $1`, name).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (t *pgTx) PutSetting(name, value string) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO dastur_settings (name, value) VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET value = EXCLUDED.value`, name, value)
	return err
}

func (t *pgTx) OutcomeTypes() (map[string]json.RawMessage, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT name, document FROM dastur_outcome_types`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var name, doc string
		if err := rows.Scan(&name, &doc); err != nil {
			return nil, err
		}
		out[name] = json.RawMessage(doc)
	}
	return out, rows.Err()
}

func (t *pgTx) PutOutcomeType(name string, doc json.RawMessage) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO dastur_outcome_types (name, document, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (name) DO UPDATE SET document = EXCLUDED.document, updated_at = EXCLUDED.updated_at`, name, string(doc))
	return err
}

func (t *pgTx) DeleteOutcomeType(name string) error {
	_, err := t.tx.ExecContext(t.ctx, `DELETE FROM dastur_outcome_types WHERE name = $1`, name)
	return err
}

func (t *pgTx) Retired(id string) (bool, error) {
	var one int
	err := t.tx.QueryRowContext(t.ctx, `SELECT 1 FROM dastur_retired WHERE policy_id = $1`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (t *pgTx) SetRetired(id string, retired bool) error {
	var err error
	if retired {
		_, err = t.tx.ExecContext(t.ctx, `INSERT INTO dastur_retired (policy_id) VALUES ($1) ON CONFLICT (policy_id) DO NOTHING`, id)
	} else {
		_, err = t.tx.ExecContext(t.ctx, `DELETE FROM dastur_retired WHERE policy_id = $1`, id)
	}
	return err
}

func (t *pgTx) RetiredIDs() ([]string, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT policy_id FROM dastur_retired ORDER BY policy_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (t *pgTx) Models() ([]json.RawMessage, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT DISTINCT ON (name) document FROM dastur_models ORDER BY name, version DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(doc))
	}
	return out, rows.Err()
}

func (t *pgTx) Model(name string) (json.RawMessage, error) {
	var doc string
	err := t.tx.QueryRowContext(t.ctx, `SELECT document FROM dastur_models WHERE name = $1 ORDER BY version DESC LIMIT 1`, name).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return json.RawMessage(doc), err
}

func (t *pgTx) ModelAuthor(name string) (string, error) {
	var author string
	err := t.tx.QueryRowContext(t.ctx, `SELECT author FROM dastur_models WHERE name = $1 ORDER BY version DESC LIMIT 1`, name).Scan(&author)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return author, err
}

func (t *pgTx) PutModel(name string, version int, author string, doc json.RawMessage) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO dastur_models (name, version, document, author) VALUES ($1, $2, $3, $4)`, name, version, string(doc), author)
	return err
}
