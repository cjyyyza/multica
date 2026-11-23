package migrations

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRequirementNotificationOwnershipUpgradeAndRollback(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `CREATE TEMP TABLE requirement (id int PRIMARY KEY);
		CREATE TEMP TABLE requirement_event (id int PRIMARY KEY);
		INSERT INTO requirement VALUES (1); INSERT INTO requirement_event VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	up := readMigrationFile(t, "9111_requirement_external_notification_owner.up.sql")
	down := readMigrationFile(t, "9111_requirement_external_notification_owner.down.sql")
	if _, err := conn.Exec(ctx, up); err != nil {
		t.Fatal(err)
	}
	var external bool
	if err := conn.QueryRow(ctx, "SELECT notifications_managed_externally FROM requirement WHERE id=1").Scan(&external); err != nil || external {
		t.Fatalf("existing delivery owner changed: external=%v err=%v", external, err)
	}
	if err := conn.QueryRow(ctx, "SELECT notifications_managed_externally FROM requirement_event WHERE id=1").Scan(&external); err != nil || external {
		t.Fatalf("historical event changed delivery owner: external=%v err=%v", external, err)
	}
	if _, err := conn.Exec(ctx, "INSERT INTO requirement_event VALUES (2, true)"); err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec(ctx, down)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "P0001" {
		t.Fatalf("expected rollback to protect the external sender, got %v", err)
	}
	if _, err := conn.Exec(ctx, "DELETE FROM requirement_event WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, down); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, up); err != nil {
		t.Fatal(err)
	}
}

func TestRequirementRollbackGuardsRejectNewWrites(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	schema := "requirement_rollback_guards_test"
	_, _ = pool.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE") })
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `SELECT set_config('search_path',$1,false)`, schema); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `
		CREATE TABLE schema_migrations(version TEXT PRIMARY KEY,applied_at TIMESTAMPTZ);
		INSERT INTO schema_migrations VALUES
			('9084_issue_wakeup_requirement_fold',now()-interval '1 hour'),
			('9085_popo_bridge_command_requirement_outbox',now()-interval '1 hour');
		CREATE TABLE requirement_wakeup(current_wakeup_id UUID,generation BIGINT);
		CREATE TABLE issue_wakeup(
			id UUID,last_triggered_comment_id UUID,updated_at TIMESTAMPTZ
		);
		INSERT INTO issue_wakeup VALUES('00000000-0000-0000-0000-000000000041',NULL,now());
		INSERT INTO requirement_wakeup VALUES('00000000-0000-0000-0000-000000000041',1);
		CREATE TABLE popo_bridge_command(
			id UUID,bridge_id UUID,requirement_id UUID,attempt INTEGER,updated_at TIMESTAMPTZ
		);
		INSERT INTO popo_bridge_command VALUES(
			'00000000-0000-0000-0000-000000000042',NULL,'00000000-0000-0000-0000-000000000043',0,now()
		);
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, readMigrationFile(t, "9084_issue_wakeup_requirement_fold.down.sql")); err == nil {
		t.Fatal("9084 down accepted a folded wakeup written after migration")
	}
	if _, err := conn.Exec(ctx, readMigrationFile(t, "9085_popo_bridge_command_requirement_outbox.down.sql")); err == nil {
		t.Fatal("9085 down accepted a command written after migration")
	}
	var wakeups, commands int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM issue_wakeup`).Scan(&wakeups); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM popo_bridge_command`).Scan(&commands); err != nil {
		t.Fatal(err)
	}
	if wakeups != 1 || commands != 1 {
		t.Fatalf("failed rollback discarded data: wakeups=%d commands=%d", wakeups, commands)
	}
}
