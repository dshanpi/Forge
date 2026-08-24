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
	if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version,applied_at) VALUES(1,?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		db.Close()
		return nil, fmt.Errorf("record schema migration: %w", err)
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
	AggregateType string
	AggregateID   string
	ProjectID     string
	TaskID        string
	Type          string
	ActorType     string
	ActorID       string
	Payload       any
	CorrelationID string
	CausationID   string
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
	event := domain.Event{
		ID: uuid.NewString(), AggregateType: in.AggregateType, AggregateID: in.AggregateID,
		ProjectID: in.ProjectID, TaskID: in.TaskID, Type: in.Type, ActorType: in.ActorType,
		ActorID: in.ActorID, Payload: payload, CreatedAt: now, CorrelationID: in.CorrelationID,
		CausationID: in.CausationID,
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO events(event_id,aggregate_type,aggregate_id,project_id,task_id,event_type,actor_type,actor_id,payload_json,created_at,correlation_id,causation_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		event.ID, event.AggregateType, event.AggregateID, event.ProjectID, event.TaskID, event.Type,
		event.ActorType, event.ActorID, string(event.Payload), event.CreatedAt.Format(time.RFC3339Nano), event.CorrelationID, event.CausationID)
	if err != nil {
		return domain.Event{}, err
	}
	event.Sequence, err = result.LastInsertId()
	return event, err
}

func (s *Store) ListEvents(ctx context.Context, after int64, projectID string, limit int) ([]domain.Event, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	query := `SELECT sequence,event_id,aggregate_type,aggregate_id,project_id,task_id,event_type,actor_type,actor_id,payload_json,created_at,correlation_id,causation_id FROM events WHERE sequence>?`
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
		if err := rows.Scan(&e.Sequence, &e.ID, &e.AggregateType, &e.AggregateID, &e.ProjectID, &e.TaskID, &e.Type, &e.ActorType, &e.ActorID, &payload, &created, &e.CorrelationID, &e.CausationID); err != nil {
			return nil, err
		}
		e.Payload = json.RawMessage(payload)
		e.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, e)
	}
	return out, rows.Err()
}
