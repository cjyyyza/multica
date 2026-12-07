package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// A database that applied an earlier build of migration 667 keeps upstream's
// nine-value CHECK. Migration 668's validate then fails on existing fork rows
// and the run never reaches the migrations that would widen it again.
func TestIssueOriginValidateHookWidensStaleConstraint(t *testing.T) {
	t.Parallel()
	admin := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	schema := fmt.Sprintf("migrate_issue_origin_hook_%d", time.Now().UnixNano())
	ident := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := admin.Exec(cleanupCtx, "DROP SCHEMA "+ident+" CASCADE"); err != nil {
			t.Errorf("cleanup schema: %v", err)
		}
	})
	pool := openTestPoolWithSearchPath(t, schema)

	// Build the stuck state: a fork-origin row exists while the constraint is
	// upstream's narrower, not-yet-validated definition.
	if _, err := pool.Exec(ctx, `
		CREATE TABLE issue (id UUID PRIMARY KEY, origin_type TEXT NULL);
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create', 'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'popo_chat', 'requirement_chat', 'requirement_delegation', 'weixin_chat'));
		INSERT INTO issue (id, origin_type) VALUES ('00000000-0000-4000-8000-000000000001', 'requirement_delegation');
		ALTER TABLE issue DROP CONSTRAINT issue_origin_type_check;
		ALTER TABLE issue ADD CONSTRAINT issue_origin_type_check
			CHECK (origin_type IN ('autopilot', 'quick_create', 'lark_chat', 'slack_chat', 'agent_create', 'dingtalk_chat', 'wecom_chat', 'telegram_chat', 'weixin_chat'))
			NOT VALID;
	`); err != nil {
		t.Fatal(err)
	}

	files := realMigrationFiles(t, []string{"668_issue_origin_weixin_chat_validate"}, "up")
	validateSQL, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(validateSQL)); err == nil {
		t.Fatal("validate unexpectedly passed against the stale constraint")
	}

	if err := widenIssueOriginConstraint(ctx, pool); err != nil {
		t.Fatalf("widen constraint before validate: %v", err)
	}

	if _, err := pool.Exec(ctx, string(validateSQL)); err != nil {
		t.Fatalf("validate after widening: %v", err)
	}
	var validated bool
	var definition string
	if err := pool.QueryRow(ctx, `
		SELECT convalidated, pg_get_constraintdef(oid)
		FROM pg_constraint
		WHERE conrelid = 'issue'::regclass AND conname = 'issue_origin_type_check'
	`).Scan(&validated, &definition); err != nil {
		t.Fatal(err)
	}
	if !validated {
		t.Fatal("constraint is still not validated")
	}
	for _, value := range []string{"popo_chat", "requirement_chat", "requirement_delegation", "weixin_chat"} {
		if !strings.Contains(definition, "'"+value+"'") {
			t.Fatalf("constraint is missing %q: %s", value, definition)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO issue (id, origin_type) VALUES ('00000000-0000-4000-8000-000000000002', 'popo_chat')`); err != nil {
		t.Fatalf("insert popo_chat after widening: %v", err)
	}
}