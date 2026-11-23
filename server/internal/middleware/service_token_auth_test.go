package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestNormalizeExternalProvider(t *testing.T) {
	valid := map[string]string{
		"popo":        "popo",
		"  POPO  ":    "popo",
		"slack-app.1": "slack-app.1",
		"wecom_bot":   "wecom_bot",
	}
	for in, want := range valid {
		got, ok := NormalizeExternalProvider(in)
		if !ok || got != want {
			t.Fatalf("NormalizeExternalProvider(%q) = (%q, %v), want (%q, true)", in, got, ok, want)
		}
	}

	invalid := []string{"", "   ", "-bad", "has space", "bad/slash", "bad:colon", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	for _, in := range invalid {
		if got, ok := NormalizeExternalProvider(in); ok {
			t.Fatalf("NormalizeExternalProvider(%q) = (%q, true), want false", in, got)
		}
	}
}

func TestNormalizeExternalID(t *testing.T) {
	got, ok := NormalizeExternalID("  Alice@Example.COM ")
	if !ok || got != "Alice@Example.COM" {
		t.Fatalf("external ID changed case: %q (valid %v)", got, ok)
	}
	for _, bad := range []string{"", "   ", "line\nbreak", "has\ttab", "null\x00byte"} {
		if _, ok := NormalizeExternalID(bad); ok {
			t.Fatalf("expected invalid external_id for %q", bad)
		}
	}
}

func TestNormalizeServiceTokenScopes(t *testing.T) {
	for _, empty := range [][]string{nil, {}} {
		if _, ok := NormalizeServiceTokenScopes(empty); ok {
			t.Fatal("a token must have an explicit, non-empty scope selection")
		}
	}

	deduped, ok := NormalizeServiceTokenScopes([]string{ScopeEventsRead, ScopeAgentsRead, ScopeEventsRead})
	if !ok || len(deduped) != 2 {
		t.Fatalf("deduped = (%v, %v), want 2 unique scopes", deduped, ok)
	}

	if _, ok := NormalizeServiceTokenScopes([]string{"unknown:scope"}); ok {
		t.Fatal("expected unknown scope to fail")
	}
}

func TestMatchServiceTokenRouteAllowAndDeny(t *testing.T) {
	r := chi.NewRouter()
	noop := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {})
	r.Route("/api/workspaces/{id}", func(r chi.Router) {
		r.Post("/external-identities/bind-tokens", noop)
		r.Post("/external-identities/lookup", noop)
		r.Get("/events/requirements", noop)
		r.Post("/requirement-requests", noop)
		r.Get("/requirements", noop)
		r.Get("/requirements/{requirementId}", noop)
		r.Post("/requirements/{requirementId}/approve", noop)
		r.Post("/requirements/{requirementId}/accept", noop)
		r.Post("/service-tokens", noop)
	})
	r.Route("/api/agents", func(r chi.Router) {
		r.Get("/", noop)
		r.Post("/", noop)
	})
	r.Route("/api/squads", func(r chi.Router) {
		r.Get("/", noop)
	})

	allowed := []struct {
		method string
		path   string
		scope  string
		actAs  bool
	}{
		{http.MethodPost, "/api/workspaces/11111111-1111-1111-1111-111111111111/external-identities/bind-tokens", ScopeIdentitiesBind, false},
		{http.MethodPost, "/api/workspaces/11111111-1111-1111-1111-111111111111/external-identities/lookup", ScopeIdentitiesRead, false},
		{http.MethodGet, "/api/workspaces/11111111-1111-1111-1111-111111111111/events/requirements", ScopeEventsRead, false},
		{http.MethodGet, "/api/agents", ScopeAgentsRead, true},
		{http.MethodGet, "/api/agents/", ScopeAgentsRead, true},
		{http.MethodGet, "/api/squads", ScopeAgentsRead, true},
		{http.MethodPost, "/api/workspaces/11111111-1111-1111-1111-111111111111/requirement-requests", ScopeRequirementsWrite, true},
		{http.MethodGet, "/api/workspaces/11111111-1111-1111-1111-111111111111/requirements", ScopeRequirementsRead, true},
		{http.MethodGet, "/api/workspaces/11111111-1111-1111-1111-111111111111/requirements/22222222-2222-2222-2222-222222222222", ScopeRequirementsRead, true},
	}
	for _, tc := range allowed {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		policy, ok := matchServiceTokenRoute(req, []chi.Routes{r})
		if !ok {
			t.Fatalf("%s %s should be allowed", tc.method, tc.path)
		}
		if policy.Scope != tc.scope || policy.ActAsMember != tc.actAs {
			t.Fatalf("%s %s policy = %+v, want scope=%s actAs=%v", tc.method, tc.path, policy, tc.scope, tc.actAs)
		}
	}

	denied := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/workspaces/11111111-1111-1111-1111-111111111111/requirements/22222222-2222-2222-2222-222222222222/approve"},
		{http.MethodPost, "/api/workspaces/11111111-1111-1111-1111-111111111111/requirements/22222222-2222-2222-2222-222222222222/accept"},
		{http.MethodPost, "/api/workspaces/11111111-1111-1111-1111-111111111111/service-tokens"},
		{http.MethodPost, "/api/agents"},
	}
	for _, tc := range denied {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if policy, ok := matchServiceTokenRoute(req, []chi.Routes{r}); ok {
			t.Fatalf("%s %s should be denied, matched %+v", tc.method, tc.path, policy)
		}
	}
}

func TestRequireServiceTokenGuard(t *testing.T) {
	called := false
	mw := RequireServiceToken(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	// Rejects non-service actor.
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces/1/external-identities/lookup", nil)
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || called {
		t.Fatalf("status=%d called=%v, want 403 and false", rec.Code, called)
	}

	// Allows verified service actor with context.
	req2 := httptest.NewRequest(http.MethodPost, "/api/workspaces/1/external-identities/lookup", nil)
	req2.Header.Set("X-Actor-Source", ActorSourceServiceToken)
	req2 = req2.WithContext(WithServiceTokenContext(req2.Context(), ServiceTokenInfo{
		TokenID:     "tok-1",
		WorkspaceID: "ws-1",
		Scopes:      []string{ScopeIdentitiesRead},
	}))
	rec2 := httptest.NewRecorder()
	mw.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !called {
		t.Fatalf("status=%d called=%v, want 200 and true", rec2.Code, called)
	}
}
