package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestOpenMigratesLeaseFencingColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forge.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE resource_leases (
		lease_id TEXT PRIMARY KEY, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
		resource_type TEXT NOT NULL, resource_id TEXT NOT NULL, purpose TEXT NOT NULL,
		status TEXT NOT NULL, expires_at TEXT NOT NULL, released_at TEXT, created_at TEXT NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE events (
		sequence INTEGER PRIMARY KEY AUTOINCREMENT, event_id TEXT NOT NULL UNIQUE,
		aggregate_type TEXT NOT NULL, aggregate_id TEXT NOT NULL, project_id TEXT NOT NULL DEFAULT '',
		task_id TEXT NOT NULL DEFAULT '', event_type TEXT NOT NULL, actor_type TEXT NOT NULL,
		actor_id TEXT NOT NULL, payload_json TEXT NOT NULL, created_at TEXT NOT NULL,
		correlation_id TEXT NOT NULL, causation_id TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var fencingToken int64
	if _, err := store.DB().Exec(`INSERT INTO resource_leases(lease_id,project_id,task_id,resource_type,resource_id,purpose,status,expires_at,created_at) VALUES('lease','project','task','board','board-1','test','released','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := store.DB().QueryRow(`SELECT fencing_token FROM resource_leases WHERE lease_id='lease'`).Scan(&fencingToken); err != nil {
		t.Fatal(err)
	}
	if fencingToken != 0 {
		t.Fatalf("migrated default fencing_token=%d", fencingToken)
	}
	if err := store.WithTx(context.Background(), func(tx *sql.Tx) error {
		_, err := AppendEvent(context.Background(), tx, EventInput{AggregateType: "migration", AggregateID: "test", Type: "migration.test", ActorType: "system", ActorID: "test", Payload: map[string]any{}})
		return err
	}); err != nil {
		t.Fatalf("append event after legacy migration: %v", err)
	}
}

func TestAppendEventAssignsAggregateVersionsAndOutboxAtomically(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	for index := 0; index < 2; index++ {
		if err := store.WithTx(ctx, func(tx *sql.Tx) error {
			_, err := AppendEvent(ctx, tx, EventInput{AggregateType: "task", AggregateID: "task-1", Type: "task.updated", ActorType: "system", ActorID: "test", Payload: map[string]int{"index": index}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	events, err := store.ListEvents(ctx, 0, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].AggregateVersion != 1 || events[1].AggregateVersion != 2 || events[0].PayloadSchemaVersion != 1 {
		t.Fatalf("events=%+v", events)
	}
	pending, err := store.ListPendingOutbox(ctx, 10)
	if err != nil || len(pending) != 2 {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}

	rollback := errors.New("rollback")
	if err := store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := AppendEvent(ctx, tx, EventInput{AggregateType: "task", AggregateID: "task-1", Type: "task.failed", ActorType: "system", ActorID: "test", Payload: map[string]any{}}); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("rollback err=%v", err)
	}
	pending, err = store.ListPendingOutbox(ctx, 10)
	if err != nil || len(pending) != 2 {
		t.Fatalf("rolled back outbox leaked: pending=%+v err=%v", pending, err)
	}
}

func TestMarkOutboxDeliveredIsIdempotent(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	var eventID string
	if err := store.WithTx(ctx, func(tx *sql.Tx) error {
		event, err := AppendEvent(ctx, tx, EventInput{AggregateType: "test", AggregateID: "one", Type: "test", ActorType: "system", ActorID: "test", Payload: map[string]any{}})
		eventID = event.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkOutboxDelivered(ctx, eventID); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkOutboxDelivered(ctx, eventID); err != nil {
		t.Fatalf("second acknowledgement: %v", err)
	}
}
