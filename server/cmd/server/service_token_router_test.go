package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/realtime"
)

func TestServiceTokenAllowedRoutesRegisteredOnRouter(t *testing.T) {
	router, _ := NewRouterWithOptions(nil, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{})
	chiRouter, ok := router.(chi.Routes)
	if !ok {
		t.Fatalf("router %T does not implement chi.Routes", router)
	}

	samplePath := func(pattern string) string {
		r := strings.NewReplacer(
			"{id}", "11111111-1111-1111-1111-111111111111",
			"{requirementId}", "22222222-2222-2222-2222-222222222222",
		)
		return r.Replace(pattern)
	}

	for _, policy := range middleware.ServiceTokenAllowedRoutes() {
		rctx := chi.NewRouteContext()
		matched := chiRouter.Find(rctx, policy.Method, samplePath(policy.Pattern))
		if matched == "" {
			t.Fatalf("service token route %s %s is not registered on main router", policy.Method, policy.Pattern)
		}
		if strings.TrimRight(matched, "/") != strings.TrimRight(policy.Pattern, "/") {
			t.Fatalf("service token route %s %s matched unexpected pattern %q", policy.Method, policy.Pattern, matched)
		}
	}

	// Verify human-only binding preview/redeem routes exist as well.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/external-identities/bind/preview"},
		{http.MethodPost, "/api/external-identities/bind/redeem"},
		{http.MethodGet, "/api/workspaces/11111111-1111-1111-1111-111111111111/service-tokens"},
		{http.MethodPost, "/api/workspaces/11111111-1111-1111-1111-111111111111/service-tokens"},
		{http.MethodDelete, "/api/workspaces/11111111-1111-1111-1111-111111111111/service-tokens/33333333-3333-3333-3333-333333333333"},
		{http.MethodGet, "/api/workspaces/11111111-1111-1111-1111-111111111111/external-identities/me"},
		{http.MethodDelete, "/api/workspaces/11111111-1111-1111-1111-111111111111/external-identities/me/33333333-3333-3333-3333-333333333333"},
	} {
		rctx := chi.NewRouteContext()
		if matched := chiRouter.Find(rctx, tc.method, tc.path); matched == "" {
			t.Fatalf("expected route %s %s to be registered on main router", tc.method, tc.path)
		}
	}
}
