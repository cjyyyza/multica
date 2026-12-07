package migrations

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const issueOriginForkValuesTestSchema = "issue_origin_fork_values_test"

var issueOriginForkValues = []string{
	"popo_chat",
	"requirement_chat",
	"requirement_delegation",
}

func TestWeixinOriginMigrationsKeepForkOriginValues(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect to Postgres: %v", err)
	}
	defer pool.Close()

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire Postgres connection: %v", err)
	}
	defer conn.Release()

	cleanup := func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+issueOriginForkValuesTestSchema+" CASCADE")
	}
	cleanup()
	t.Cleanup(cleanup)
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+issueOriginForkValuesTestSchema); err != nil {
		t.Fatalf("create isolated migration schema: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT set_config('search_path', $1, false)`, issueOriginForkValuesTestSchema); err != nil {
		t.Fatalf("set isolated migration search path: %v", err)
	}

	if _, err := conn.Exec(ctx, `
		CREATE TABLE issue (
			id UUID PRIMARY KEY,
			origin_type TEXT NULL
		);
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create', 'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'popo_chat', 'requirement_chat', 'requirement_delegation'));
	`); err != nil {
		t.Fatalf("create pre-Weixin fork issue table: %v", err)
	}

	for index, origin := range issueOriginForkValues {
		id := "00000000-0000-4000-8000-00000000010" + string(rune('0'+index))
		if _, err := conn.Exec(ctx, `INSERT INTO issue (id, origin_type) VALUES ($1, $2)`, id, origin); err != nil {
			t.Fatalf("insert %s row before Weixin migrations: %v", origin, err)
		}
	}

	applyMigrationFile(t, ctx, conn.Conn(), "667_issue_origin_weixin_chat.up.sql")
	assertIssueOriginConstraint(t, ctx, conn.Conn(), false, append(issueOriginForkValues, "weixin_chat"))

	applyMigrationFile(t, ctx, conn.Conn(), "668_issue_origin_weixin_chat_validate.up.sql")
	assertIssueOriginConstraint(t, ctx, conn.Conn(), true, append(issueOriginForkValues, "weixin_chat"))
	if _, err := conn.Exec(ctx, `INSERT INTO issue (id, origin_type) VALUES ($1, 'weixin_chat')`, "00000000-0000-4000-8000-000000000120"); err != nil {
		t.Fatalf("insert weixin_chat after validation: %v", err)
	}

	applyMigrationFile(t, ctx, conn.Conn(), "668_issue_origin_weixin_chat_validate.down.sql")
	assertIssueOriginConstraint(t, ctx, conn.Conn(), false, append(issueOriginForkValues, "weixin_chat"))
	if _, err := conn.Exec(ctx, `DELETE FROM issue WHERE origin_type = 'weixin_chat'`); err != nil {
		t.Fatalf("remove Weixin row before narrowing rollback: %v", err)
	}

	applyMigrationFile(t, ctx, conn.Conn(), "667_issue_origin_weixin_chat.down.sql")
	assertIssueOriginConstraint(t, ctx, conn.Conn(), true, issueOriginForkValues, "weixin_chat")
	if _, err := conn.Exec(ctx, `INSERT INTO issue (id, origin_type) VALUES ($1, 'weixin_chat')`, "00000000-0000-4000-8000-000000000121"); !isCheckViolation(err) {
		t.Fatalf("insert weixin_chat after narrowing rollback: got %v, want check violation", err)
	}
}

func TestIssueOriginForkValuesRepairMigration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect to Postgres: %v", err)
	}
	defer pool.Close()

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire Postgres connection: %v", err)
	}
	defer conn.Release()

	cleanup := func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+issueOriginForkValuesTestSchema+" CASCADE")
	}
	cleanup()
	t.Cleanup(cleanup)
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+issueOriginForkValuesTestSchema); err != nil {
		t.Fatalf("create isolated migration schema: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT set_config('search_path', $1, false)`, issueOriginForkValuesTestSchema); err != nil {
		t.Fatalf("set isolated migration search path: %v", err)
	}

	if _, err := conn.Exec(ctx, `
		CREATE TABLE issue (
			id UUID PRIMARY KEY,
			origin_type TEXT NULL
		);
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create', 'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat'));
	`); err != nil {
		t.Fatalf("create upstream-only issue table: %v", err)
	}

	applyMigrationFile(t, ctx, conn.Conn(), "9112_issue_origin_fork_values_repair.up.sql")
	assertIssueOriginConstraint(t, ctx, conn.Conn(), true, append(issueOriginForkValues, "weixin_chat"))
	for index, origin := range issueOriginForkValues {
		id := "00000000-0000-4000-8000-00000000020" + string(rune('0'+index))
		if _, err := conn.Exec(ctx, `INSERT INTO issue (id, origin_type) VALUES ($1, $2)`, id, origin); err != nil {
			t.Fatalf("insert %s after repair: %v", origin, err)
		}
	}

	applyMigrationFile(t, ctx, conn.Conn(), "9112_issue_origin_fork_values_repair.down.sql")
	assertIssueOriginConstraint(t, ctx, conn.Conn(), true, append(issueOriginForkValues, "weixin_chat"))
}

func assertIssueOriginConstraint(t *testing.T, ctx context.Context, conn *pgx.Conn, wantValidated bool, wantValues []string, forbidden ...string) {
	t.Helper()
	var validated bool
	var definition string
	if err := conn.QueryRow(ctx, `
		SELECT convalidated, pg_get_constraintdef(oid)
		FROM pg_constraint
		WHERE conrelid = 'issue'::regclass AND conname = 'issue_origin_type_check'
	`).Scan(&validated, &definition); err != nil {
		t.Fatalf("inspect issue origin constraint: %v", err)
	}
	if validated != wantValidated {
		t.Fatalf("constraint validated = %t, want %t", validated, wantValidated)
	}
	for _, value := range wantValues {
		if !strings.Contains(definition, "'"+value+"'") {
			t.Fatalf("constraint is missing %q: %s", value, definition)
		}
	}
	for _, value := range forbidden {
		if strings.Contains(definition, "'"+value+"'") {
			t.Fatalf("constraint still allows %q: %s", value, definition)
		}
	}
}