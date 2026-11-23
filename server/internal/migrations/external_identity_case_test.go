package migrations

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestExternalIdentityCaseUpgrade(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("could not connect to the migration test database")
	}
	defer conn.Close(ctx)
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TEMP TABLE requirement_event (id uuid); SET search_path TO pg_temp; CREATE TEMP TABLE member (workspace_id uuid, user_id uuid)")
	applyMigrationFile(t, ctx, conn, "9101_workspace_service_tokens_and_external_identities.up.sql")
	applyMigrationFile(t, ctx, conn, "9104_workspace_external_identity_external_index.up.sql")
	applyMigrationFile(t, ctx, conn, "9105_workspace_external_identity_user_index.up.sql")
	exec(`
		INSERT INTO workspace_external_identity(workspace_id, user_id, provider, external_id)
		SELECT '00000000-0000-4000-8000-000000000001', gen_random_uuid(), provider, subject FROM (VALUES
			('popo', 'person@example.test'), ('chat', '12345'), ('chat', 'folded')
		) AS subjects(provider, subject);
		INSERT INTO workspace_external_identity_bind_token(token_hash, workspace_id, service_token_id,
			provider, external_id, expires_at, redeemed_by, redeemed_at)
		SELECT subject, gen_random_uuid(), gen_random_uuid(), provider, subject, now() + interval '15 minutes',
			CASE WHEN redeemed THEN gen_random_uuid() END, CASE WHEN redeemed THEN now() END FROM (VALUES
			('popo', 'person@example.test', false), ('chat', '12345', false),
			('chat', 'pending', false), ('chat', 'folded', true)
		) AS subjects(provider, subject, redeemed);
		INSERT INTO member SELECT workspace_id, user_id FROM workspace_external_identity;
	`)
	var before db.WorkspaceExternalIdentity
	if err := conn.QueryRow(ctx, "SELECT id, workspace_id, user_id FROM workspace_external_identity WHERE external_id = 'folded'").Scan(&before.ID, &before.WorkspaceID, &before.UserID); err != nil {
		t.Fatal(err)
	}
	applyMigrationFile(t, ctx, conn, "9110_case_sensitive_external_identities.up.sql")
	var retained, pending, consent []string
	if err := conn.QueryRow(ctx, `SELECT
		ARRAY(SELECT external_id FROM workspace_external_identity WHERE external_id IS NOT NULL ORDER BY external_id),
		ARRAY(SELECT external_id FROM workspace_external_identity_bind_token WHERE redeemed_at IS NULL AND expires_at > now() ORDER BY external_id),
		ARRAY(SELECT external_id FROM workspace_external_identity_bind_token WHERE redeemed_at IS NOT NULL)`).Scan(&retained, &pending, &consent); err != nil {
		t.Fatal(err)
	}
	if len(retained) != 2 || retained[0] != "12345" || retained[1] != "person@example.test" ||
		len(pending) != 2 || pending[0] != "12345" || pending[1] != "person@example.test" ||
		len(consent) != 1 || consent[0] != "folded" {
		t.Fatalf("after upgrade: bindings %v, usable links %v, historical consent %v", retained, pending, consent)
	}
	var audited bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workspace_external_identity WHERE
		id = $1 AND user_id = $2 AND provider = 'chat' AND external_id IS NULL AND previous_external_id = 'folded')`, before.ID, before.UserID).Scan(&audited); err != nil || !audited {
		t.Fatalf("original binding must remain available for audit: %v", err)
	}
	q := db.New(conn)
	if _, err := q.GetWorkspaceExternalIdentityByExternalID(ctx, db.GetWorkspaceExternalIdentityByExternalIDParams{
		WorkspaceID: before.WorkspaceID, Provider: "chat", ExternalID: "folded",
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("unconfirmed identity was eligible for delegation: %v", err)
	}
	rows, err := q.ListWorkspaceExternalIdentitiesByProviderAndUserIDs(ctx, db.ListWorkspaceExternalIdentitiesByProviderAndUserIDsParams{
		WorkspaceID: before.WorkspaceID, Provider: "chat", UserIds: []pgtype.UUID{before.UserID},
	})
	if err != nil || len(rows) != 0 {
		t.Fatalf("reverse lookup returned unconfirmed identities: %v (%v)", rows, err)
	}
	other := util.MustParseUUID("00000000-0000-4000-8000-000000000002")
	create := func(user pgtype.UUID, subject string) db.WorkspaceExternalIdentity {
		t.Helper()
		row, err := q.CreateWorkspaceExternalIdentity(ctx, db.CreateWorkspaceExternalIdentityParams{
			WorkspaceID: before.WorkspaceID, UserID: user, Provider: "chat", ExternalID: subject,
		})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	if otherBinding := create(other, "folded"); otherBinding.ID == before.ID {
		t.Fatal("confirming another member overwrote the unconfirmed member's binding")
	}
	confirmed := create(before.UserID, "Folded")
	if confirmed.ID != before.ID || confirmed.ExternalID.String != "Folded" || confirmed.PreviousExternalID.String != "folded" {
		t.Fatal("member confirmation did not update their own original record")
	}
	if _, err := conn.Exec(ctx, readMigrationFile(t, "9110_case_sensitive_external_identities.down.sql")); err == nil {
		t.Fatal("rollback accepted a confirmed case-sensitive identity")
	}
	exec("DELETE FROM workspace_external_identity WHERE provider = 'chat' AND external_id IN ('Folded', 'folded')")
	applyMigrationFile(t, ctx, conn, "9110_case_sensitive_external_identities.down.sql")
}
