package store

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/dshanpi/Forge/internal/domain"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("database path is required")
	}
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	if err := ensureColumn(db, "worker_runs", "output_schema", "TEXT NOT NULL DEFAULT 'worker-code-result-v1'"); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate worker_runs.output_schema: %w", err)
	}
	if err := ensureColumn(db, "worker_runs", "context_manifest_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate worker_runs.context_manifest_id: %w", err)
	}
	if err := ensureColumn(db, "worker_runs", "attempt", "INTEGER NOT NULL DEFAULT 1"); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate worker_runs.attempt: %w", err)
	}
	if err := ensureColumn(db, "resource_leases", "fencing_token", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate resource_leases.fencing_token: %w", err)
	}
	if err := ensureColumn(db, "resource_leases", "heartbeat_at", "TEXT"); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate resource_leases.heartbeat_at: %w", err)
	}
	if err := ensureColumn(db, "events", "aggregate_version", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate events.aggregate_version: %w", err)
	}
	if err := ensureColumn(db, "events", "payload_schema_version", "INTEGER NOT NULL DEFAULT 1"); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate events.payload_schema_version: %w", err)
	}
	for _, migration := range []struct{ table, column, declaration string }{
		{"tasks", "baseline_id", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "objective", "TEXT NOT NULL DEFAULT ''"},
		{"tasks", "write_scope_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"tasks", "expected_outputs_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"tasks", "max_attempts", "INTEGER NOT NULL DEFAULT 3"},
		{"tasks", "attempt_count", "INTEGER NOT NULL DEFAULT 0"},
		{"tasks", "no_progress_count", "INTEGER NOT NULL DEFAULT 0"},
		{"tasks", "due_at", "TEXT"},
		{"tasks", "version", "INTEGER NOT NULL DEFAULT 1"},
		{"task_dependencies", "dependency_type", "TEXT NOT NULL DEFAULT 'finish_to_start'"},
		{"artifacts", "build_run_id", "TEXT"},
		{"artifacts", "logical_name", "TEXT NOT NULL DEFAULT ''"},
		{"artifacts", "build_profile_version", "TEXT NOT NULL DEFAULT ''"},
		{"artifacts", "status", "TEXT NOT NULL DEFAULT 'candidate'"},
		{"validator_runs", "target_type", "TEXT NOT NULL DEFAULT ''"},
		{"validator_runs", "target_id", "TEXT NOT NULL DEFAULT ''"},
		{"validator_runs", "target_digest", "TEXT NOT NULL DEFAULT ''"},
		{"validator_runs", "validator_version", "TEXT NOT NULL DEFAULT 'v1'"},
		{"validator_runs", "environment", "TEXT NOT NULL DEFAULT 'unspecified'"},
		{"validator_runs", "authoritative", "INTEGER NOT NULL DEFAULT 0"},
		{"validator_runs", "evidence_refs_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"validator_runs", "result_key", "TEXT NOT NULL DEFAULT ''"},
		{"doc_publications", "doc_version_id", "TEXT"},
		{"doc_publications", "operation_id", "TEXT"},
		{"doc_publications", "target_digest", "TEXT NOT NULL DEFAULT ''"},
		{"doc_publications", "public_url", "TEXT NOT NULL DEFAULT ''"},
		{"doc_publications", "previous_publication_id", "TEXT NOT NULL DEFAULT ''"},
		{"doc_publications", "authoritative", "INTEGER NOT NULL DEFAULT 0"},
		{"change_requests", "title", "TEXT NOT NULL DEFAULT ''"},
		{"change_requests", "impact_snapshot_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"change_requests", "proposed_baseline_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"change_requests", "resulting_baseline_id", "TEXT NOT NULL DEFAULT ''"},
		{"evidence", "authoritative", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if err := ensureColumn(db, migration.table, migration.column, migration.declaration); err != nil {
			db.Close()
			return nil, fmt.Errorf("migrate %s.%s: %w", migration.table, migration.column, err)
		}
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS events_aggregate_version ON events(aggregate_type,aggregate_id,aggregate_version) WHERE aggregate_version > 0`); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate events aggregate version index: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO build_profile_versions(build_profile_id,version,host_id,config_json,created_at) SELECT build_profile_id,version,host_id,config_json,created_at FROM build_profiles`); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate immutable build profile versions: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(1,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record schema migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(2,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record fencing migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(3,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record outbox migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(4,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record context manifest migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(5,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record task model migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(6,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record supervisor run migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(7,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record build run migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(8,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record validator provenance migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(9,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record immutable documentation migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(10,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record requirement trace migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(11,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record change request migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(12,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record task attempt migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(13,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record hardware test plan migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(14,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record evidence authority migration: %w", err)
	}
	return &Store{db: db}, nil
}

func ensureColumn(db *sql.DB, table, column, declaration string) error {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	_, err = db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` ` + declaration)
	return err
}

func (s *Store) Close() error { return s.db.Close() }
func (s *Store) DB() *sql.DB  { return s.db }

func (s *Store) WithTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

type EventInput struct {
	AggregateType        string
	AggregateID          string
	ProjectID            string
	TaskID               string
	Type                 string
	ActorType            string
	ActorID              string
	Payload              any
	CorrelationID        string
	CausationID          string
	PayloadSchemaVersion int
}

func AppendEvent(ctx context.Context, tx *sql.Tx, in EventInput) (domain.Event, error) {
	payload, err := json.Marshal(in.Payload)
	if err != nil {
		return domain.Event{}, err
	}
	if in.CorrelationID == "" {
		in.CorrelationID = uuid.NewString()
	}
	now := time.Now().UTC()
	if in.PayloadSchemaVersion <= 0 {
		in.PayloadSchemaVersion = 1
	}
	event := domain.Event{
		ID: uuid.NewString(), AggregateType: in.AggregateType, AggregateID: in.AggregateID,
		ProjectID: in.ProjectID, TaskID: in.TaskID, Type: in.Type, ActorType: in.ActorType,
		ActorID: in.ActorID, Payload: payload, CreatedAt: now, CorrelationID: in.CorrelationID,
		CausationID: in.CausationID, PayloadSchemaVersion: in.PayloadSchemaVersion,
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(aggregate_version),0)+1 FROM events WHERE aggregate_type=? AND aggregate_id=?`, event.AggregateType, event.AggregateID).Scan(&event.AggregateVersion); err != nil {
		return domain.Event{}, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO events(event_id,aggregate_type,aggregate_id,aggregate_version,project_id,task_id,event_type,actor_type,actor_id,payload_json,created_at,correlation_id,causation_id,payload_schema_version) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		event.ID, event.AggregateType, event.AggregateID, event.AggregateVersion, event.ProjectID, event.TaskID, event.Type,
		event.ActorType, event.ActorID, string(event.Payload), event.CreatedAt.Format(time.RFC3339Nano), event.CorrelationID, event.CausationID, event.PayloadSchemaVersion)
	if err != nil {
		return domain.Event{}, err
	}
	event.Sequence, err = result.LastInsertId()
	if err != nil {
		return domain.Event{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO outbox(event_id,topic,status,available_at,created_at) VALUES(?,'domain_event','pending',?,?)`, event.ID, event.CreatedAt.Format(time.RFC3339Nano), event.CreatedAt.Format(time.RFC3339Nano))
	return event, err
}

func (s *Store) ListEvents(ctx context.Context, after int64, projectID string, limit int) ([]domain.Event, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	query := `SELECT sequence,event_id,aggregate_type,aggregate_id,aggregate_version,project_id,task_id,event_type,actor_type,actor_id,payload_json,created_at,correlation_id,causation_id,payload_schema_version FROM events WHERE sequence>?`
	args := []any{after}
	if projectID != "" {
		query += ` AND project_id=?`
		args = append(args, projectID)
	}
	query += ` ORDER BY sequence LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Event, 0)
	for rows.Next() {
		var e domain.Event
		var payload, created string
		if err := rows.Scan(&e.Sequence, &e.ID, &e.AggregateType, &e.AggregateID, &e.AggregateVersion, &e.ProjectID, &e.TaskID, &e.Type, &e.ActorType, &e.ActorID, &payload, &created, &e.CorrelationID, &e.CausationID, &e.PayloadSchemaVersion); err != nil {
			return nil, err
		}
		e.Payload = json.RawMessage(payload)
		e.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) ListPendingOutbox(ctx context.Context, limit int) ([]domain.Event, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT e.sequence,e.event_id,e.aggregate_type,e.aggregate_id,e.aggregate_version,e.project_id,e.task_id,e.event_type,e.actor_type,e.actor_id,e.payload_json,e.created_at,e.correlation_id,e.causation_id,e.payload_schema_version FROM outbox o JOIN events e ON e.event_id=o.event_id WHERE o.status='pending' AND o.available_at<=? ORDER BY o.outbox_id LIMIT ?`, time.Now().UTC().Format(time.RFC3339Nano), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []domain.Event
	for rows.Next() {
		var event domain.Event
		var payload, created string
		if err := rows.Scan(&event.Sequence, &event.ID, &event.AggregateType, &event.AggregateID, &event.AggregateVersion, &event.ProjectID, &event.TaskID, &event.Type, &event.ActorType, &event.ActorID, &payload, &created, &event.CorrelationID, &event.CausationID, &event.PayloadSchemaVersion); err != nil {
			return nil, err
		}
		event.Payload = json.RawMessage(payload)
		event.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		events = append(events, event)
	}
	return events, rows.Err()
}

func (s *Store) MarkOutboxDelivered(ctx context.Context, eventID string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE outbox SET status='delivered',attempts=attempts+1,delivered_at=?,last_error='' WHERE event_id=? AND status='pending'`, time.Now().UTC().Format(time.RFC3339Nano), eventID)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected != 1 {
		var status string
		if err := s.db.QueryRowContext(ctx, `SELECT status FROM outbox WHERE event_id=?`, eventID).Scan(&status); err == nil && status == "delivered" {
			return nil
		}
		return fmt.Errorf("outbox event %s does not exist", eventID)
	}
	return nil
}
