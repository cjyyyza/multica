package handler

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestRequirementEventCursorSurvivesOutOfOrderCommits(t *testing.T) {
	ctx := context.Background()
	ws := parseUUID(dbfx.Workspace(t, "Event feed", "feed-"+uuid.NewString()))
	dbfx.Cleanup(t, `DELETE FROM requirement_event WHERE workspace_id = $1`, ws)
	insert := func(q *db.Queries, action string) (db.RequirementEvent, error) {
		return q.AppendRequirementEvent(ctx, db.AppendRequirementEventParams{
			WorkspaceID: ws, RequirementID: parseUUID(uuid.NewString()), ActorType: "system",
			Action: action, EntityRefs: []byte("{}"),
		})
	}
	page := func(after int64) []db.RequirementEvent {
		t.Helper()
		rows, err := testHandler.Queries.ListRequirementEventsAfterSeq(ctx, db.ListRequirementEventsAfterSeqParams{
			WorkspaceID: ws, AfterSeq: after, Actions: []string{}, PageLimit: 50,
		})
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}

	firstTx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer firstTx.Rollback(ctx)
	first, err := insert(db.New(firstTx), "first")
	if err != nil {
		t.Fatal(err)
	}
	secondTx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer secondTx.Rollback(ctx)
	if _, err := secondTx.Exec(ctx, "SET LOCAL lock_timeout = '100ms'"); err != nil {
		t.Fatal(err)
	}
	second, err := insert(db.New(secondTx), "second")
	var lockErr *pgconn.PgError
	mustRetry := errors.As(err, &lockErr) && lockErr.Code == "55P03"
	switch {
	case mustRetry:
		if err := secondTx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	case err != nil:
		t.Fatal(err)
	default:
		if err := secondTx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	observed := page(0)
	var cursor int64
	if len(observed) > 0 {
		cursor = observed[len(observed)-1].Seq
	}
	if err := firstTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if mustRetry {
		second, err = insert(testHandler.Queries, "second")
		if err != nil {
			t.Fatal(err)
		}
	}
	observed = append(observed, page(cursor)...)
	if len(observed) != 2 || observed[0].ID != first.ID || observed[1].ID != second.ID || observed[0].Seq >= observed[1].Seq {
		t.Fatalf("cursor %d skipped or reordered a committed event: got %+v", cursor, observed)
	}
}

func TestNativeRequirementNotificationOwnerAndEventState(t *testing.T) {
	enableRequirementFlowForTest(t)
	for _, origin := range []string{"member", "service"} {
		t.Run(origin, func(t *testing.T) {
			_, agent := newRequirementClaudeAgent(t, "Event feed "+origin)
			input := service.CreateNativeRequirementRequest{ExternalRef: "feed-" + origin, AgentID: agent, Idea: "Test notification ownership"}
			path := "/api/workspaces/" + testWorkspaceID + "/requirement-requests"
			req := requirementRequest(testUserID, http.MethodPost, path, input, input.ExternalRef, "id", testWorkspaceID)
			create, readEvents := testHandler.CreateNativeRequirement, testHandler.ListRequirementEvents
			var token string
			if origin == "service" {
				token = createIdentityTestToken(t, middleware.ScopeRequirementsWrite, middleware.ScopeEventsRead).Token
				dbfx.Insert(t, "workspace_external_identity", testutil.Cols{
					"workspace_id": testWorkspaceID, "user_id": testUserID, "provider": "feed-test", "external_id": "MemberID",
				})
				req = testutil.WithHeaders(serviceTokenRequest(http.MethodPost, path, token, input),
					"Idempotency-Key", input.ExternalRef, middleware.HeaderActAsProvider, "feed-test", middleware.HeaderActAsExternalID, "MemberID")
				create = serviceTokenTestRouter(testHandler)
				readEvents = create
			}
			detail := createNativeRequirementFromRequest(t, create, req)
			var planID string
			dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE requirement_id=$1 AND mode='plan'`, detail.ID).Scan(&planID)
			dbfx.Exec(t, `UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1`, planID)
			candidate := submitCandidateForTest(t, agent, planID, detail.ID, *detail.ChatSessionID, validCandidateRequest(t, detail, detail.Revision), input.ExternalRef+"-candidate")
			count := dbfx.Count(t, `SELECT count(*) FROM popo_bridge_command WHERE requirement_id=$1 AND requirement_kind='requirement_status'`, detail.ID)
			if (origin == "service" && count != 0) || (origin == "member" && count == 0) {
				t.Errorf("candidate from %s produced %d bridge notifications", origin, count)
			}
			plan, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(planID))
			if err != nil {
				t.Fatal(err)
			}
			completeRequirementDelegationTask(t, plan)
			approved := approveRequirementDelegationForTest(t, candidate, input.ExternalRef+"-approve")
			if origin == "member" {
				// A handoff affects future notifications, including when old pages are read for the first time.
				dbfx.Exec(t, `UPDATE requirement SET notifications_managed_externally=true WHERE id=$1`, detail.ID)
			}
			updateRequirementParticipantsForTest(t, testUserID, detail.ID, requirementParticipantsBody(approved.Requirement.Revision,
				service.RequirementParticipantInput{UserID: testUserID, Roles: []string{"requester", "approver"}}), input.ExternalRef+"-participants")
			path = "/api/workspaces/" + testWorkspaceID + "/events/requirements?requirement_id=" + detail.ID + "&actions=approved,participants_updated"
			req = requirementRequest(testUserID, http.MethodGet, path, nil, "", "id", testWorkspaceID)
			if token != "" {
				req = serviceTokenRequest(http.MethodGet, path, token, nil)
			}
			var feed ListRequirementEventsResponse
			testutil.Call(t, readEvents, req).Want(http.StatusOK).JSON(&feed)
			if len(feed.Events) != 2 || feed.Events[0].Requirement == nil || feed.Events[0].Requirement.State != "executing" || approved.Requirement.State != feed.Events[0].Requirement.State {
				t.Fatalf("approved requirement state %q disagrees with event feed: %+v", approved.Requirement.State, feed.Events)
			}
			if feed.Events[0].Action != "approved" || feed.Events[0].NotificationsManagedExternally != (origin == "service") ||
				feed.Events[1].Action != "participants_updated" || !feed.Events[1].NotificationsManagedExternally {
				t.Errorf("event ownership changed across handoff for %s: %+v", origin, feed.Events)
			}
		})
	}
}
