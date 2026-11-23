package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	// ServiceTokenPrefix identifies workspace-scoped service tokens (mst_).
	ServiceTokenPrefix = "mst_"

	// ActorSourceServiceToken is stamped on X-Actor-Source by Auth middleware
	// for verified mst_ credentials. Client-supplied values are stripped first.
	ActorSourceServiceToken = "service_token"

	// HeaderServiceTokenID is stamped by Auth middleware for verified mst_ tokens.
	HeaderServiceTokenID = "X-Service-Token-ID"

	// HeaderActAsProvider and HeaderActAsExternalID let a trusted caller holding
	// an mst_ service token act on behalf of a bound workspace member on
	// allow-listed standard workspace routes.
	HeaderActAsProvider   = "X-Act-As-Provider"
	HeaderActAsExternalID = "X-Act-As-External-ID"

	// Service token scopes.
	ScopeIdentitiesBind    = "identities:bind"
	ScopeIdentitiesRead    = "identities:read"
	ScopeAgentsRead        = "agents:read"
	ScopeRequirementsRead  = "requirements:read"
	ScopeRequirementsWrite = "requirements:write"
	ScopeEventsRead        = "events:read"

	errServiceTokenWorkspaceMismatch = "service token is bound to a different workspace"
)

var AllServiceTokenScopes = []string{
	ScopeIdentitiesBind,
	ScopeIdentitiesRead,
	ScopeAgentsRead,
	ScopeRequirementsRead,
	ScopeRequirementsWrite,
	ScopeEventsRead,
}

var externalProviderPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

const maxExternalIDRunes = 256

// NormalizeExternalProvider canonicalizes an external identity provider key.
func NormalizeExternalProvider(raw string) (string, bool) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if !externalProviderPattern.MatchString(v) {
		return "", false
	}
	return v, true
}

// External IDs are opaque. Only the provider adapter knows whether case is significant.
func NormalizeExternalID(raw string) (string, bool) {
	v := strings.TrimSpace(raw)
	if v == "" || strings.ContainsAny(v, "\r\n\t\x00") || utf8.RuneCountInString(v) > maxExternalIDRunes {
		return "", false
	}
	return v, true
}

// NormalizeServiceTokenScopes validates and deduplicates requested scopes.
func NormalizeServiceTokenScopes(raw []string) ([]string, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		trimmed := strings.TrimSpace(s)
		if !slices.Contains(AllServiceTokenScopes, trimmed) {
			return nil, false
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out, true
}

// ServiceTokenRoutePolicy defines one route an mst_ service token may call.
type ServiceTokenRoutePolicy struct {
	Method      string
	Pattern     string
	Scope       string
	ActAsMember bool
}

// ServiceTokenAllowedRoutes returns the exact (Method, Pattern) allow-list for
// mst_ service tokens. Service tokens reuse standard workspace APIs when acting
// for a bound member, and stay strictly excluded from human-only decisions
// (approve, accept, reject, cancel, credential management, workspace settings).
func ServiceTokenAllowedRoutes() []ServiceTokenRoutePolicy {
	return []ServiceTokenRoutePolicy{
		// Service-level primitives (no member impersonation headers allowed).
		{Method: http.MethodPost, Pattern: "/api/workspaces/{id}/external-identities/bind-tokens", Scope: ScopeIdentitiesBind, ActAsMember: false},
		{Method: http.MethodPost, Pattern: "/api/workspaces/{id}/external-identities/lookup", Scope: ScopeIdentitiesRead, ActAsMember: false},
		{Method: http.MethodGet, Pattern: "/api/workspaces/{id}/events/requirements", Scope: ScopeEventsRead, ActAsMember: false},

		// Standard member APIs invoked on behalf of a bound external identity.
		{Method: http.MethodGet, Pattern: "/api/agents", Scope: ScopeAgentsRead, ActAsMember: true},
		{Method: http.MethodGet, Pattern: "/api/squads", Scope: ScopeAgentsRead, ActAsMember: true},
		{Method: http.MethodPost, Pattern: "/api/workspaces/{id}/requirement-requests", Scope: ScopeRequirementsWrite, ActAsMember: true},
		{Method: http.MethodGet, Pattern: "/api/workspaces/{id}/requirements", Scope: ScopeRequirementsRead, ActAsMember: true},
		{Method: http.MethodGet, Pattern: "/api/workspaces/{id}/requirements/{requirementId}", Scope: ScopeRequirementsRead, ActAsMember: true},
	}
}

func normalizeRoutePattern(pattern string) string {
	if len(pattern) > 1 {
		return strings.TrimRight(pattern, "/")
	}
	return pattern
}

func matchServiceTokenRoute(r *http.Request, routes []chi.Routes) (ServiceTokenRoutePolicy, bool) {
	pattern := normalizeRoutePattern(taskRoutePattern(r, routes))
	if pattern == "" {
		return ServiceTokenRoutePolicy{}, false
	}
	for _, policy := range ServiceTokenAllowedRoutes() {
		if policy.Method == r.Method && normalizeRoutePattern(policy.Pattern) == pattern {
			return policy, true
		}
	}
	return ServiceTokenRoutePolicy{}, false
}

// ServiceTokenInfo carries verified service-token metadata in request context.
type ServiceTokenInfo struct {
	TokenID     string
	WorkspaceID string
	Scopes      []string
}

// ServiceTokenFromContext returns the verified service token info when present.
func ServiceTokenFromContext(ctx context.Context) (ServiceTokenInfo, bool) {
	info, ok := ctx.Value(ctxKeyServiceToken).(ServiceTokenInfo)
	return info, ok
}

// HasScope reports whether the service token holds the required scope.
func (s ServiceTokenInfo) HasScope(scope string) bool {
	return slices.Contains(s.Scopes, scope)
}

// ServiceTokenIDFromContext returns the verified service token UUID when present.
func ServiceTokenIDFromContext(ctx context.Context) string {
	info, ok := ServiceTokenFromContext(ctx)
	if !ok {
		return ""
	}
	return info.TokenID
}

// WithServiceTokenContext attaches service token info to ctx (used by middleware and tests).
func WithServiceTokenContext(ctx context.Context, info ServiceTokenInfo) context.Context {
	return context.WithValue(ctx, ctxKeyServiceToken, info)
}

func writeJSONErrorCode(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": msg,
		"code":  code,
	})
}

func authenticateServiceToken(w http.ResponseWriter, r *http.Request, next http.Handler, queries *db.Queries, tokenString string, routes []chi.Routes) {
	if queries == nil {
		http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
		return
	}

	row, err := queries.GetActiveWorkspaceServiceTokenByHash(r.Context(), auth.HashToken(tokenString))
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Error("auth: failed to lookup service token", "path", r.URL.Path, "error", err)
		}
		http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
		return
	}

	policy, allowed := matchServiceTokenRoute(r, routes)
	if !allowed {
		writeJSONErrorCode(w, http.StatusForbidden, "service_token_route_denied", "service token is not allowed on this route")
		return
	}
	if !slices.Contains(row.Scopes, policy.Scope) {
		writeJSONErrorCode(w, http.StatusForbidden, "service_token_scope_denied", "service token does not have required scope: "+policy.Scope)
		return
	}

	boundWorkspaceID := uuidToString(row.WorkspaceID)
	// Reject explicit workspace selectors (headers/query) targeting another workspace.
	if checkBoundTokenWorkspaceTarget(w, r, queries, boundWorkspaceID, errServiceTokenWorkspaceMismatch) {
		return
	}
	// If the route carries a workspace {id} path parameter, verify it matches the
	// token's bound workspace before handing off to downstream handlers.
	if urlWS := routeURLParam(r, routes, "id"); urlWS != "" && strings.HasPrefix(normalizeRoutePattern(policy.Pattern), "/api/workspaces/{id}/") {
		parsed, parseErr := util.ParseUUID(urlWS)
		if parseErr != nil {
			http.Error(w, `{"error":"invalid workspace_id"}`, http.StatusBadRequest)
			return
		}
		if util.UUIDToString(parsed) != boundWorkspaceID {
			writeJSONErrorCode(w, http.StatusForbidden, "service_token_workspace_mismatch", errServiceTokenWorkspaceMismatch)
			return
		}
	}

	tokenID := uuidToString(row.ID)
	hasProviderHeader := strings.TrimSpace(r.Header.Get(HeaderActAsProvider)) != ""
	hasExternalIDHeader := strings.TrimSpace(r.Header.Get(HeaderActAsExternalID)) != ""

	if !policy.ActAsMember {
		if hasProviderHeader || hasExternalIDHeader {
			writeJSONErrorCode(w, http.StatusBadRequest, "act_as_headers_forbidden", "member impersonation headers are not allowed on service endpoints")
			return
		}
	} else {
		provider, okProvider := NormalizeExternalProvider(r.Header.Get(HeaderActAsProvider))
		if !okProvider {
			writeJSONErrorCode(w, http.StatusBadRequest, "invalid_external_provider", HeaderActAsProvider+" header must be a valid lowercase provider identifier")
			return
		}
		externalID, okExternal := NormalizeExternalID(r.Header.Get(HeaderActAsExternalID))
		if !okExternal {
			writeJSONErrorCode(w, http.StatusBadRequest, "invalid_external_id", HeaderActAsExternalID+" header is required and must be valid")
			return
		}

		binding, err := queries.GetWorkspaceExternalIdentityByExternalID(r.Context(), db.GetWorkspaceExternalIdentityByExternalIDParams{
			WorkspaceID: row.WorkspaceID,
			Provider:    provider,
			ExternalID:  externalID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeJSONErrorCode(w, http.StatusForbidden, "external_identity_not_bound", "external identity is not bound to a Multica member in this workspace")
				return
			}
			slog.Error("auth: failed to resolve external identity", "workspace_id", boundWorkspaceID, "provider", provider, "error", err)
			http.Error(w, `{"error":"failed to resolve external identity"}`, http.StatusInternalServerError)
			return
		}

		member, err := queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
			UserID:      binding.UserID,
			WorkspaceID: row.WorkspaceID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeJSONErrorCode(w, http.StatusForbidden, "external_identity_not_bound", "external identity is not bound to an active member in this workspace")
				return
			}
			slog.Error("auth: failed to verify external identity membership", "workspace_id", boundWorkspaceID, "error", err)
			http.Error(w, `{"error":"failed to verify workspace membership"}`, http.StatusInternalServerError)
			return
		}

		user, err := queries.GetUser(r.Context(), member.UserID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeJSONErrorCode(w, http.StatusForbidden, "external_identity_not_bound", "bound Multica user account is unavailable")
				return
			}
			slog.Error("auth: failed to verify external identity user", "workspace_id", boundWorkspaceID, "error", err)
			http.Error(w, `{"error":"failed to verify user account"}`, http.StatusInternalServerError)
			return
		}
		resolvedUserID := uuidToString(user.ID)
		if rejectTemporarilyDisabledUser(w, r, resolvedUserID, user.Email, ActorSourceServiceToken) {
			return
		}

		r.Header.Set("X-User-ID", resolvedUserID)
		r.Header.Set("X-User-Email", user.Email)
	}

	if touchErr := queries.TouchWorkspaceServiceTokenLastUsed(r.Context(), row.ID); touchErr != nil {
		slog.Warn("auth: failed to update service token last_used_at", "token_id", tokenID, "error", touchErr)
	}

	r.Header.Set("X-Workspace-ID", boundWorkspaceID)
	r.Header.Set("X-Actor-Source", ActorSourceServiceToken)
	r.Header.Set(HeaderServiceTokenID, tokenID)

	ctx := WithServiceTokenContext(r.Context(), ServiceTokenInfo{
		TokenID:     tokenID,
		WorkspaceID: boundWorkspaceID,
		Scopes:      row.Scopes,
	})
	next.ServeHTTP(w, r.WithContext(ctx))
}

func routeURLParam(r *http.Request, routes []chi.Routes, key string) string {
	if len(routes) == 0 || routes[0] == nil {
		return ""
	}
	rctx := chi.NewRouteContext()
	if routes[0].Find(rctx, r.Method, r.URL.Path) == "" {
		return ""
	}
	return rctx.URLParam(key)
}

// RequireServiceToken gates service-only endpoints to verified mst_ tokens.
func RequireServiceToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Actor-Source") != ActorSourceServiceToken {
			writeJSONErrorCode(w, http.StatusForbidden, "service_token_required", "this endpoint requires a workspace service token")
			return
		}
		if _, ok := ServiceTokenFromContext(r.Context()); !ok {
			writeJSONErrorCode(w, http.StatusUnauthorized, "invalid_service_token", "missing service token context")
			return
		}
		next.ServeHTTP(w, r)
	})
}
