package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestRequireHumanOrServiceActor(t *testing.T) {
	run := func(actorSource, userID string) int {
		called := false
		mw := RequireHumanOrServiceActor(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodPost, "/api/workspaces/1/requirement-requests", nil)
		if actorSource != "" {
			req.Header.Set("X-Actor-Source", actorSource)
		}
		if userID != "" {
			req.Header.Set("X-User-ID", userID)
		}
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK && !called {
			t.Fatal("expected inner handler to run on 200")
		}
		return rec.Code
	}

	if got := run("", "user-1"); got != http.StatusOK {
		t.Fatalf("human status = %d, want 200", got)
	}
	if got := run(middleware.ActorSourceServiceToken, "user-1"); got != http.StatusOK {
		t.Fatalf("service_token with bound user status = %d, want 200", got)
	}
	if got := run(middleware.ActorSourceServiceToken, ""); got != http.StatusForbidden {
		t.Fatalf("service_token without user status = %d, want 403", got)
	}
	if got := run("task_token", "user-1"); got != http.StatusForbidden {
		t.Fatalf("task_token status = %d, want 403", got)
	}
	if got := run("cloud_pat", "user-1"); got != http.StatusForbidden {
		t.Fatalf("cloud_pat status = %d, want 403", got)
	}
}

func TestBuildRequirementEventTargetAndParticipants(t *testing.T) {
	reqID := parseUUID("11111111-1111-1111-1111-111111111111")
	requesterID := parseUUID("22222222-2222-2222-2222-222222222222")
	issueID := parseUUID("33333333-3333-3333-3333-333333333333")
	target := buildRequirementEventTarget(db.Requirement{
		ID:          reqID,
		ExternalID:  "ext-1",
		IntakeState: "awaiting_approval",
		Revision:    3,
		RequesterID: requesterID,
		IssueID:     issueID,
	}, "blocked", "https://app.multica.ai", "my-ws")

	if target.ChatURL != "https://app.multica.ai/my-ws/chat?requirement=11111111-1111-1111-1111-111111111111" {
		t.Fatalf("unexpected ChatURL: %q", target.ChatURL)
	}
	if target.IssueURL != "https://app.multica.ai/my-ws/issues/33333333-3333-3333-3333-333333333333" {
		t.Fatalf("unexpected IssueURL: %q", target.IssueURL)
	}

	uA := parseUUID("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	uB := parseUUID("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	grouped := groupEventParticipants([]db.RequirementParticipant{
		{UserID: uB, Role: "viewer"},
		{UserID: uA, Role: "requester"},
		{UserID: uA, Role: "approver"},
	})
	if len(grouped) != 2 || len(grouped[0].Roles) != 2 || grouped[0].Roles[0] != "approver" || grouped[0].Roles[1] != "requester" {
		t.Fatalf("unexpected grouped participants: %+v", grouped)
	}
}

func serviceTokenTestRouter(h *Handler) http.HandlerFunc {
	router := chi.NewRouter()
	router.Use(middleware.Auth(h.Queries, nil, nil, nil, router))
	router.With(middleware.RequireWorkspaceMember(h.Queries)).Get("/api/agents", h.ListAgents)
	router.Route("/api/workspaces/{id}", func(r chi.Router) {
		r.With(middleware.RequireWorkspaceMemberFromURL(h.Queries, "id"), RequireHumanOrServiceActor).Post("/requirement-requests", h.CreateNativeRequirement)
		r.With(middleware.RequireServiceToken).Post("/external-identities/bind-tokens", h.CreateExternalIdentityBindToken)
		r.With(middleware.RequireServiceToken).Post("/external-identities/lookup", h.LookupExternalIdentities)
		r.Get("/events/requirements", h.ListRequirementEvents)
	})
	return router.ServeHTTP
}

func createIdentityTestToken(t *testing.T, scopes ...string) CreateWorkspaceServiceTokenResponse {
	t.Helper()
	req := newRequest(http.MethodPost, "/api/workspaces/"+testWorkspaceID+"/service-tokens", CreateWorkspaceServiceTokenRequest{
		Name: "Integration test", Scopes: scopes,
	})
	var token CreateWorkspaceServiceTokenResponse
	testutil.Call(t, testHandler.CreateWorkspaceServiceToken, withURLParam(req, "id", testWorkspaceID)).Want(http.StatusCreated).JSON(&token)
	t.Cleanup(func() {
		dbfx.Exec(t, "DELETE FROM workspace_external_identity_bind_token WHERE service_token_id = $1", token.ServiceToken.ID)
		dbfx.Exec(t, "DELETE FROM workspace_service_token WHERE id = $1", token.ServiceToken.ID)
	})
	return token
}

func serviceTokenRequest(method, path, credential string, body any) *http.Request {
	return testutil.WithHeaders(testutil.JSONRequest(method, path, body), "Authorization", "Bearer "+credential)
}

func TestServiceTokenExternalIdentityAndEventFlow(t *testing.T) {
	h := &Handler{Queries: testHandler.Queries, TxStarter: testPool, cfg: Config{AppURL: "https://multica.example.test"}}
	router := serviceTokenTestRouter(h)
	wsPath := "/api/workspaces/" + testWorkspaceID
	bindPath := wsPath + "/external-identities/bind-tokens"
	bind := CreateExternalIdentityBindTokenRequest{Provider: "company", ExternalID: "UserCase"}
	previous := dbfx.Insert(t, "workspace_external_identity", testutil.Cols{
		"workspace_id": testWorkspaceID, "user_id": testUserID, "provider": bind.Provider, "previous_external_id": "usercase",
	})
	createPath := wsPath + "/service-tokens"
	for _, body := range []string{`{"name":"Missing scopes"}`, `{"name":"Null scopes","scopes":null}`, `{"name":"No scopes","scopes":[]}`} {
		req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, createPath, body), "X-User-ID", testUserID)
		testutil.Call(t, h.CreateWorkspaceServiceToken, withURLParam(req, "id", testWorkspaceID)).Want(http.StatusBadRequest)
	}
	token := createIdentityTestToken(t, middleware.ScopeIdentitiesBind, middleware.ScopeIdentitiesRead, middleware.ScopeEventsRead, middleware.ScopeAgentsRead)
	var issued CreateExternalIdentityBindTokenResponse
	testutil.Call(t, router, serviceTokenRequest(http.MethodPost, bindPath, token.Token, bind)).Want(http.StatusCreated).JSON(&issued)
	link, err := url.Parse(issued.BindURL)
	if err != nil || link.Query().Get("token") == "" {
		t.Fatal("no binding link returned")
	}
	oldPreview := "/api/external-identities/bind/preview?" + link.RawQuery
	// Model another delivery after the cooldown without changing either clock.
	dbfx.Exec(t, "UPDATE workspace_external_identity_bind_token SET created_at = statement_timestamp() - interval '31 seconds' WHERE service_token_id = $1", token.ServiceToken.ID)
	testutil.Call(t, router, serviceTokenRequest(http.MethodPost, bindPath, token.Token, bind)).Want(http.StatusCreated).JSON(&issued)
	testutil.Call(t, h.PreviewExternalIdentityBindToken, newRequest(http.MethodGet, oldPreview, nil)).Want(http.StatusGone)
	link, err = url.Parse(issued.BindURL)
	if err != nil || link.Query().Get("token") == "" {
		t.Fatal("no replacement binding link returned")
	}
	rawBindToken := link.Query().Get("token")
	previewPath := "/api/external-identities/bind/preview?" + link.RawQuery
	var preview PreviewExternalIdentityBindTokenResponse
	testutil.Call(t, h.PreviewExternalIdentityBindToken, newRequest(http.MethodGet, previewPath, nil)).Want(http.StatusOK).JSON(&preview)
	if preview.Provider != bind.Provider || preview.ExternalID != bind.ExternalID {
		t.Fatalf("preview changed the external identity: %+v", preview)
	}

	redeemBody := RedeemExternalIdentityBindTokenRequest{Token: rawBindToken}
	redeem := func() *testutil.Response {
		return testutil.Call(t, h.RedeemExternalIdentityBindToken, newRequest(http.MethodPost, "/api/external-identities/bind/redeem", redeemBody))
	}
	var identity ExternalIdentityResponse
	redeem().Want(http.StatusOK).JSON(&identity)
	if identity.ID != previous || identity.UserID != testUserID || identity.ExternalID != bind.ExternalID {
		t.Fatalf("unexpected redeemed identity: %+v", identity)
	}
	redeem().Want(http.StatusGone)
	var bound CreateExternalIdentityBindTokenResponse
	testutil.Call(t, router, serviceTokenRequest(http.MethodPost, bindPath, token.Token, bind)).Want(http.StatusOK).JSON(&bound)
	if !bound.Bound || bound.UserID != testUserID {
		t.Fatalf("expected existing binding, got %+v", bound)
	}

	lookup := func(input LookupExternalIdentitiesRequest) []ExternalIdentityResponse {
		var result LookupExternalIdentitiesResponse
		path := wsPath + "/external-identities/lookup"
		testutil.Call(t, router, serviceTokenRequest(http.MethodPost, path, token.Token, input)).Want(http.StatusOK).JSON(&result)
		return result.Identities
	}
	rows := lookup(LookupExternalIdentitiesRequest{Provider: bind.Provider, UserIDs: []string{testUserID}})
	if len(rows) != 1 || rows[0].ExternalID != bind.ExternalID {
		t.Fatalf("lookup changed the external identity: %+v", rows)
	}
	rows = lookup(LookupExternalIdentitiesRequest{Provider: bind.Provider, ExternalIDs: []string{"usercase"}})
	if len(rows) != 0 {
		t.Fatal("distinct upstream subjects matched the same account")
	}

	agentID := createHandlerTestAgent(t, "binding-visible-agent", []byte(`{"example":"test-value"}`))
	getAgent := func(resp *testutil.Response) AgentResponse {
		t.Helper()
		var agents []AgentResponse
		resp.Want(http.StatusOK).JSON(&agents)
		for _, agent := range agents {
			if agent.ID == agentID {
				return agent
			}
		}
		t.Fatal("bound member's visible agent is missing")
		return AgentResponse{}
	}
	listReq := func(externalID string) *http.Request {
		return testutil.WithHeaders(serviceTokenRequest(http.MethodGet, "/api/agents", token.Token, nil),
			middleware.HeaderActAsProvider, bind.Provider, middleware.HeaderActAsExternalID, externalID)
	}
	// Use the full handler's runtime and workspace services for discovery.
	listRouter := serviceTokenTestRouter(testHandler)
	delegated := getAgent(testutil.Call(t, listRouter, listReq(bind.ExternalID)))
	if !delegated.McpConfigRedacted || string(delegated.McpConfig) != "null" {
		t.Fatal("delegated discovery returned the owner's managed MCP configuration")
	}
	human := getAgent(testutil.Call(t, testHandler.ListAgents, newRequest(http.MethodGet, "/api/agents", nil)))
	if human.McpConfigRedacted || string(human.McpConfig) == "null" {
		t.Fatal("agent owner lost access to their managed MCP configuration")
	}

	var events ListRequirementEventsResponse
	testutil.Call(t, router, serviceTokenRequest(http.MethodGet, wsPath+"/events/requirements", token.Token, nil)).Want(http.StatusOK).JSON(&events)
	if events.NextCursor == "" {
		t.Fatal("event feed returned an empty cursor")
	}
	deleteReq := newRequest(http.MethodDelete, wsPath+"/external-identities/me/"+identity.ID, nil)
	deleteReq = testutil.WithURLParams(deleteReq, "id", testWorkspaceID, "bindingId", identity.ID)
	testutil.Call(t, h.DeleteMyExternalIdentity, deleteReq).Want(http.StatusNoContent)
	testutil.Call(t, listRouter, listReq(bind.ExternalID)).Want(http.StatusForbidden)

	// The unbound distinct subject can obtain its own link, with the same issuer.
	bind.ExternalID = "usercase"
	testutil.Call(t, router, serviceTokenRequest(http.MethodPost, bindPath, token.Token, bind)).Want(http.StatusCreated).JSON(&issued)
	pending, err := url.Parse(issued.BindURL)
	if err != nil || pending.Query().Get("token") == "" {
		t.Fatal("no link for the distinct external subject")
	}
	revokeReq := newRequest(http.MethodDelete, createPath+"/"+token.ServiceToken.ID, nil)
	revokeReq = testutil.WithURLParams(revokeReq, "id", testWorkspaceID, "tokenId", token.ServiceToken.ID)
	testutil.Call(t, h.RevokeWorkspaceServiceToken, revokeReq).Want(http.StatusNoContent)
	previewReq := newRequest(http.MethodGet, "/api/external-identities/bind/preview?"+pending.RawQuery, nil)
	testutil.Call(t, h.PreviewExternalIdentityBindToken, previewReq).Want(http.StatusGone)
	testutil.Call(t, router, serviceTokenRequest(http.MethodGet, wsPath+"/events/requirements", token.Token, nil)).Want(http.StatusUnauthorized)
}

type concurrentBindTxStarter struct {
	txStarter
	started chan struct{}
	release chan struct{}
}

func (s *concurrentBindTxStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.txStarter.Begin(ctx)
	if err == nil {
		s.started <- struct{}{}
		<-s.release
	}
	return tx, err
}

func TestServiceTokenSimultaneousBindIssuance(t *testing.T) {
	barrier := &concurrentBindTxStarter{txStarter: testPool, started: make(chan struct{}, 2), release: make(chan struct{})}
	h := &Handler{Queries: testHandler.Queries, TxStarter: barrier, cfg: Config{AppURL: "https://multica.example.test"}}
	router := serviceTokenTestRouter(h)
	path := "/api/workspaces/" + testWorkspaceID + "/external-identities/bind-tokens"
	result := make(chan *httptest.ResponseRecorder, 2)
	replies := []string{
		createIdentityTestToken(t, middleware.ScopeIdentitiesBind).Token,
		createIdentityTestToken(t, middleware.ScopeIdentitiesBind).Token,
	}
	for _, credential := range replies {
		go func() {
			req := serviceTokenRequest(http.MethodPost, path, credential, CreateExternalIdentityBindTokenRequest{Provider: "company", ExternalID: "Concurrent"})
			rec := httptest.NewRecorder()
			router(rec, req)
			result <- rec
		}()
	}
	for range replies {
		select {
		case <-barrier.started:
		case <-time.After(5 * time.Second):
			close(barrier.release)
			t.Fatal("both issuers must reach the transaction")
		}
	}
	close(barrier.release)
	got := make(map[int]int)
	for range replies {
		resp := <-result
		got[resp.Code]++
		if resp.Code == http.StatusTooManyRequests && resp.Header().Get("Retry-After") == "" {
			t.Fatal("missing Retry-After")
		}
	}
	if got[http.StatusCreated] != 1 || got[http.StatusTooManyRequests] != 1 {
		t.Fatalf("concurrent deliveries should issue one link in the cooldown, got %v", got)
	}
}
