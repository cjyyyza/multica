package middleware

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskpolicy"
)

func uuidToString(u pgtype.UUID) string { return util.UUIDToString(u) }

// rejectDeniedUser writes the response and returns true when the
// authenticated user's account has been deleted, is temporarily disabled, or
// is outside ACCESS_ALLOWED_EMAILS. email is the credential's own email claim
// when it carries one; otherwise the allowlist resolves it from userID.
func rejectDeniedUser(w http.ResponseWriter, r *http.Request, userID, email, authPath string) bool {
	if err := auth.CheckAccountNotDeleted(r.Context(), userID); err != nil {
		if errors.Is(err, auth.ErrAccountDeleted) {
			slog.Info(
				"auth: deleted account rejected",
				"path", r.URL.Path,
				"user_id", userID,
				"auth_path", authPath,
			)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(auth.AccountDeletedBody))
			return true
		}
		slog.Error("auth: account state check failed", "path", r.URL.Path, "user_id", userID, "error", err)
		writeError(w, http.StatusServiceUnavailable, "failed to verify account access")
		return true
	}
	if auth.IsTemporarilyDisabledUser(userID, email) {
		slog.Warn(
			"auth: temporarily disabled user rejected",
			"path", r.URL.Path,
			"user_id", userID,
			"auth_path", authPath,
		)
		writeError(w, http.StatusForbidden, auth.TemporarilyDisabledUserError)
		return true
	}
	if err := auth.CheckUserAccess(r.Context(), userID, email); err != nil {
		if errors.Is(err, auth.ErrAccessNotAllowed) {
			slog.Warn(
				"auth: user outside access allowlist rejected",
				"path", r.URL.Path,
				"user_id", userID,
				"auth_path", authPath,
			)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(auth.AccessNotAllowedBody))
			return true
		}
		slog.Error("auth: access allowlist check failed", "path", r.URL.Path, "user_id", userID, "error", err)
		writeError(w, http.StatusServiceUnavailable, "failed to verify account access")
		return true
	}
	return false
}

// Auth middleware validates JWT tokens or Personal Access Tokens.
// Token sources (in priority order):
//  1. Authorization: Bearer <token> header (PAT or JWT)
//  2. multica_auth HttpOnly cookie (JWT) — requires valid CSRF token for state-changing requests
//
// Sets X-User-ID and X-User-Email headers on the request for downstream handlers.
//
// patCache is optional; when non-nil, PAT lookups are cached with a short
// TTL (auth.AuthCacheTTL). On cache hit the middleware skips both the DB
// SELECT and the last_used_at UPDATE — last_used_at is therefore refreshed
// at most once per TTL window per token, not per request.
//
// cfSigner is optional; when non-nil, a session renewed here also gets fresh
// CloudFront cookies. It is wired into THIS middleware rather than left to
// RefreshCloudFrontCookies because renewal is what makes the two clocks
// diverge: every route group that can renew must re-sign, and only the
// renewer knows it renewed. A group that mounts Auth without the CDN
// middleware (the plugin bridge) would otherwise slide the session forward
// while leaving the CDN policy pinned to the original login.
// routes optionally restricts workspace service tokens and plan/execute task
// tokens to the exact route policy mounted by the caller.
func Auth(queries *db.Queries, patCache *auth.PATCache, cfSigner *auth.CloudFrontSigner, routes ...chi.Routes) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Identity, actor-source, and policy headers are server-set only —
			// strip any client-supplied values unconditionally before any auth
			// branch runs. This prevents smuggling X-User-ID on user-less
			// credentials (such as mst_ service tokens), forging X-User-Email,
			// forging X-Actor-Source or X-Service-Token-ID, or replaying an
			// observable (agent_id, task_id) pair on a normal JWT/PAT
			// (MUL-3428, #4313).
			r.Header.Del("X-User-ID")
			r.Header.Del("X-User-Email")
			r.Header.Del("X-Actor-Source")
			r.Header.Del("X-Agent-ID")
			r.Header.Del("X-Task-ID")
			r.Header.Del(HeaderServiceTokenID)
			r.Header.Del(taskpolicy.HeaderTaskMode)
			r.Header.Del(taskpolicy.HeaderRequirementID)
			r.Header.Del(taskpolicy.HeaderChatSessionID)

			tokenString, fromCookie := extractToken(r)
			if tokenString == "" {
				slog.Debug("auth: no token found", "path", r.URL.Path)
				http.Error(w, `{"error":"missing authorization"}`, http.StatusUnauthorized)
				return
			}

			// Cookie-based auth requires CSRF validation for state-changing methods.
			if fromCookie && !auth.ValidateCSRF(r) {
				slog.Debug("auth: CSRF validation failed", "path", r.URL.Path)
				http.Error(w, `{"error":"CSRF validation failed"}`, http.StatusForbidden)
				return
			}

			// Workspace-scoped service token: "mst_" prefix. Verified directly
			// against Postgres (no stale cache), gated by exact route + scope
			// allow-list, and optionally resolves X-Act-As-Provider +
			// X-Act-As-External-ID into an authoritative member identity for
			// standard workspace APIs.
			if strings.HasPrefix(tokenString, ServiceTokenPrefix) {
				authenticateServiceToken(w, r, next, queries, tokenString, routes)
				return
			}

			// Agent task token: "mat_" prefix. Minted by the server at
			// task-claim time and injected by the daemon into the agent
			// process. Authoritative for actor identity — the bound
			// (user_id, agent_id, task_id, workspace_id) triple is
			// written into request headers here, OVERRIDING whatever the
			// client sent, so a downstream actor-resolver cannot be
			// tricked by a client that strips or forges X-Agent-ID /
			// X-Task-ID. Human-only endpoints (e.g. agent env
			// management) reject requests authenticated this way; see
			// `actorSourceFromRequest`. MUL-2600.
			if strings.HasPrefix(tokenString, "mat_") {
				if queries == nil {
					http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
					return
				}
				hash := auth.HashToken(tokenString)
				tt, err := queries.GetTaskTokenByHash(r.Context(), hash)
				if err != nil {
					if errors.Is(err, pgx.ErrNoRows) {
						slog.Warn("auth: invalid task token", "path", r.URL.Path, "error", err)
						http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
						return
					}
					if r.Context().Err() == context.Canceled && errors.Is(err, context.Canceled) {
						w.WriteHeader(StatusClientClosedRequest)
						return
					}
					slog.Warn("auth: task token lookup unavailable", "path", r.URL.Path, "error", err)
					http.Error(w, `{"error":"task token lookup unavailable"}`, http.StatusServiceUnavailable)
					return
				}
				mode, modeErr := taskpolicy.NormalizeMode(tt.Mode)
				if modeErr != nil || !taskTokenModeScopeValid(tt, mode) {
					slog.Warn("auth: task token mode or requirement scope is invalid", "path", r.URL.Path, "mode", tt.Mode, "error", modeErr)
					http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
					return
				}
				if mode == taskpolicy.ModePlan && !planTaskRequestAllowed(r, routes) {
					http.Error(w, `{"error":"plan mode tool is not allowed","code":"plan_mode_tool_denied"}`, http.StatusForbidden)
					return
				}
				if mode == taskpolicy.ModeExecute && !requirementTaskWriteRequestAllowed(r, routes) {
					http.Error(w, `{"error":"requirement task action is not allowed","code":"requirement_task_action_denied"}`, http.StatusForbidden)
					return
				}
				userID := uuidToString(tt.UserID)
				if rejectDeniedUser(w, r, userID, "", "task_token") {
					return
				}
				boundWorkspaceID := uuidToString(tt.WorkspaceID)
				// An explicit workspace selector that disagrees with the
				// token's binding is rejected here, BEFORE the overwrite
				// below erases what the client asked for. Silently
				// swapping the target let a request for workspace B run
				// against A (GitHub #9403).
				if checkTaskTokenWorkspaceTarget(w, r, queries, boundWorkspaceID) {
					return
				}
				r.Header.Set("X-User-ID", userID)
				r.Header.Set("X-Agent-ID", uuidToString(tt.AgentID))
				r.Header.Set("X-Task-ID", uuidToString(tt.TaskID))
				r.Header.Set("X-Workspace-ID", boundWorkspaceID)
				r.Header.Set(taskpolicy.HeaderTaskMode, mode)
				if tt.RequirementID.Valid {
					r.Header.Set(taskpolicy.HeaderRequirementID, uuidToString(tt.RequirementID))
				}
				if tt.ChatSessionID.Valid {
					r.Header.Set(taskpolicy.HeaderChatSessionID, uuidToString(tt.ChatSessionID))
				}
				// X-Actor-Source flags the auth path so resolveActor and
				// any owner-only handler can deny without re-querying the
				// token table. The value "task_token" is the only signal
				// this header is allowed to carry — strip anything else a
				// client tried to send.
				r.Header.Set("X-Actor-Source", "task_token")
				run := NewTaskRun(tt.UserID, tt.AgentOwnerID, tt.OriginatorUserID, tt.AccountableUserID)
				next.ServeHTTP(w, r.WithContext(WithTaskRun(r.Context(), run)))
				return
			}

			// PAT: tokens starting with "mul_"
			if strings.HasPrefix(tokenString, "mul_") {
				hash := auth.HashToken(tokenString)

				// Cache hit: TTL has not expired, the token was valid the
				// last time we looked, and nothing has invalidated the
				// entry since. Skip the DB SELECT and the last_used_at
				// UPDATE — last_used_at is bumped once per TTL window.
				if userID, ok := patCache.Get(r.Context(), hash); ok {
					if rejectDeniedUser(w, r, userID, "", "pat_cache") {
						return
					}
					r.Header.Set("X-User-ID", userID)
					next.ServeHTTP(w, r.WithContext(withPersonalAccessToken(r.Context())))
					return
				}

				if queries == nil {
					http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
					return
				}
				pat, err := queries.GetPersonalAccessTokenByHash(r.Context(), hash)
				if err != nil {
					if errors.Is(err, pgx.ErrNoRows) {
						slog.Warn("auth: invalid PAT", "path", r.URL.Path, "error", err)
						http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
						return
					}
					slog.Warn("auth: PAT lookup unavailable", "path", r.URL.Path, "error", err)
					http.Error(w, `{"error":"pat lookup unavailable"}`, http.StatusServiceUnavailable)
					return
				}

				userID := uuidToString(pat.UserID)
				if rejectDeniedUser(w, r, userID, "", "pat") {
					return
				}
				r.Header.Set("X-User-ID", userID)

				// Clamp cache TTL to the token's remaining lifetime so a
				// PAT expiring in <AuthCacheTTL can't continue passing
				// auth on a cache hit after expires_at.
				var expiresAt time.Time
				if pat.ExpiresAt.Valid {
					expiresAt = pat.ExpiresAt.Time
				}
				patCache.Set(r.Context(), hash, userID, auth.TTLForExpiry(time.Now(), expiresAt))

				// Cache miss = TTL expired (or first use after revoke /
				// process restart). Refresh last_used_at; subsequent hits
				// within the TTL window skip this write entirely.
				go queries.UpdatePersonalAccessTokenLastUsed(context.Background(), pat.ID)

				next.ServeHTTP(w, r.WithContext(withPersonalAccessToken(r.Context())))
				return
			}

			// JWT
			token, err := jwt.Parse(tokenString, func(token *jwt.Token) (any, error) {
				if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
					return nil, jwt.ErrSignatureInvalid
				}
				return auth.JWTSecret(), nil
			})
			if err != nil || !token.Valid {
				slog.Warn("auth: invalid token", "path", r.URL.Path, "error", err)
				http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
				return
			}

			claims, ok := token.Claims.(jwt.MapClaims)
			if !ok {
				slog.Warn("auth: invalid claims", "path", r.URL.Path)
				http.Error(w, `{"error":"invalid claims"}`, http.StatusUnauthorized)
				return
			}

			sub, ok := claims["sub"].(string)
			if !ok || strings.TrimSpace(sub) == "" {
				slog.Warn("auth: invalid claims", "path", r.URL.Path)
				http.Error(w, `{"error":"invalid claims"}`, http.StatusUnauthorized)
				return
			}
			email, _ := claims["email"].(string)
			if rejectDeniedUser(w, r, sub, email, "jwt") {
				return
			}
			r.Header.Set("X-User-ID", sub)
			if email != "" {
				r.Header.Set("X-User-Email", email)
			}

			// Sliding session: a browser that keeps using the app keeps its
			// cookie, instead of being logged out on the anniversary of its
			// login. No-op until the session drops below half its TTL
			// (MUL-7436).
			r = renewCookieSession(w, r, claims, fromCookie, cfSigner)

			next.ServeHTTP(w, r)
		})
	}
}

// extractToken returns the bearer token and whether it came from a cookie.
// Priority: Authorization header > multica_auth cookie.
func extractToken(r *http.Request) (token string, fromCookie bool) {
	if authHeader := r.Header.Get("Authorization"); authHeader != "" {
		tokenString := strings.TrimPrefix(authHeader, "Bearer ")
		if tokenString != authHeader {
			return tokenString, false
		}
	}

	if cookie, err := r.Cookie(auth.AuthCookieName); err == nil && cookie.Value != "" {
		return cookie.Value, true
	}

	return "", false
}
