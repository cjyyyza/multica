package handler

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	ExternalIdentityBindTokenPrefix = "exbind_"
	ExternalIdentityBindTokenTTL    = 15 * time.Minute
	ExternalIdentityBindRateLimit   = 30 * time.Second
	maxExternalIdentityLookupBatch  = 200
)

type ExternalIdentityResponse struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	UserID      string `json:"user_id"`
	Provider    string `json:"provider"`
	ExternalID  string `json:"external_id"`
	BoundAt     string `json:"bound_at"`
	UpdatedAt   string `json:"updated_at"`
}

type ListMyExternalIdentitiesResponse struct {
	Identities []ExternalIdentityResponse `json:"identities"`
}

type CreateExternalIdentityBindTokenRequest struct {
	Provider   string `json:"provider"`
	ExternalID string `json:"external_id"`
}

type CreateExternalIdentityBindTokenResponse struct {
	Bound     bool   `json:"bound"`
	UserID    string `json:"user_id,omitempty"`
	BindURL   string `json:"bind_url,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

type LookupExternalIdentitiesRequest struct {
	Provider    string   `json:"provider"`
	UserIDs     []string `json:"user_ids,omitempty"`
	ExternalIDs []string `json:"external_ids,omitempty"`
}

type LookupExternalIdentitiesResponse struct {
	Identities []ExternalIdentityResponse `json:"identities"`
}

type PreviewExternalIdentityBindTokenResponse struct {
	WorkspaceID   string `json:"workspace_id"`
	WorkspaceName string `json:"workspace_name"`
	Provider      string `json:"provider"`
	ExternalID    string `json:"external_id"`
	ExpiresAt     string `json:"expires_at"`
}

type RedeemExternalIdentityBindTokenRequest struct {
	Token string `json:"token"`
}

func externalIdentityToResponse(row db.WorkspaceExternalIdentity) ExternalIdentityResponse {
	return ExternalIdentityResponse{
		ID:          uuidToString(row.ID),
		WorkspaceID: uuidToString(row.WorkspaceID),
		UserID:      uuidToString(row.UserID),
		Provider:    row.Provider,
		ExternalID:  row.ExternalID.String,
		BoundAt:     timestampToString(row.BoundAt),
		UpdatedAt:   timestampToString(row.UpdatedAt),
	}
}

func validAbsoluteAppURL(raw string) (string, bool) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", false
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", false
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return "", false
	}
	return trimmed, true
}

func lockExternalIdentitySubject(ctx context.Context, q *db.Queries, ws pgtype.UUID, provider, externalID string) error {
	return q.LockExternalIdentitySubject(ctx, db.LockExternalIdentitySubjectParams{
		WorkspaceID: ws, Provider: provider, ExternalID: externalID,
	})
}

func activeBindTokenIssuer(w http.ResponseWriter, r *http.Request, q *db.Queries, ws, issuer pgtype.UUID) bool {
	_, err := q.GetActiveWorkspaceServiceTokenByID(r.Context(), db.GetActiveWorkspaceServiceTokenByIDParams{
		ID: issuer, WorkspaceID: ws,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeErrorCode(w, http.StatusGone, "bind_token_revoked", "the issuing service token was revoked")
		return false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to verify issuing service token")
		return false
	}
	return true
}

func (h *Handler) requireServiceTokenWorkspace(w http.ResponseWriter, r *http.Request) (pgtype.UUID, pgtype.UUID, bool) {
	info, ok := middleware.ServiceTokenFromContext(r.Context())
	if !ok || r.Header.Get("X-Actor-Source") != middleware.ActorSourceServiceToken {
		writeErrorCode(w, http.StatusForbidden, "service_token_required", "this endpoint requires a workspace service token")
		return pgtype.UUID{}, pgtype.UUID{}, false
	}
	tokenUUID, err := util.ParseUUID(info.TokenID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid service token")
		return pgtype.UUID{}, pgtype.UUID{}, false
	}
	boundWSUUID, err := util.ParseUUID(info.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid workspace_id")
		return pgtype.UUID{}, pgtype.UUID{}, false
	}
	if wsParam := workspaceIDFromURL(r, "id"); wsParam != "" {
		wsUUID, ok := parseUUIDOrBadRequest(w, wsParam, "workspace id")
		if !ok {
			return pgtype.UUID{}, pgtype.UUID{}, false
		}
		if wsUUID != boundWSUUID {
			writeErrorCode(w, http.StatusForbidden, "service_token_workspace_mismatch", "service token is bound to a different workspace")
			return pgtype.UUID{}, pgtype.UUID{}, false
		}
	}
	return boundWSUUID, tokenUUID, true
}

// CreateExternalIdentityBindToken handles POST /api/workspaces/{id}/external-identities/bind-tokens.
// Service-token only (identities:bind). Returns {bound: true, user_id} if the
// external identity is already bound to an active workspace member; otherwise
// mints a single-use 15-minute /auth/bind confirmation link.
func (h *Handler) CreateExternalIdentityBindToken(w http.ResponseWriter, r *http.Request) {
	wsUUID, tokenUUID, ok := h.requireServiceTokenWorkspace(w, r)
	if !ok {
		return
	}
	var req CreateExternalIdentityBindTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	provider, okProvider := middleware.NormalizeExternalProvider(req.Provider)
	if !okProvider {
		writeError(w, http.StatusBadRequest, "provider must be a valid lowercase identifier")
		return
	}
	externalID, okExternal := middleware.NormalizeExternalID(req.ExternalID)
	if !okExternal {
		writeError(w, http.StatusBadRequest, "external_id is required and must be valid")
		return
	}

	if h.TxStarter == nil {
		writeError(w, http.StatusInternalServerError, "database transaction starter not configured")
		return
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to begin transaction")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	qtx := h.Queries.WithTx(tx)
	if !activeBindTokenIssuer(w, r, qtx, wsUUID, tokenUUID) {
		return
	}
	if err := lockExternalIdentitySubject(r.Context(), qtx, wsUUID, provider, externalID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to lock external identity")
		return
	}

	existing, err := qtx.GetWorkspaceExternalIdentityByExternalID(r.Context(), db.GetWorkspaceExternalIdentityByExternalIDParams{
		WorkspaceID: wsUUID,
		Provider:    provider,
		ExternalID:  externalID,
	})
	if err == nil {
		if _, mErr := qtx.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
			UserID:      existing.UserID,
			WorkspaceID: wsUUID,
		}); mErr == nil {
			writeJSON(w, http.StatusOK, CreateExternalIdentityBindTokenResponse{
				Bound:  true,
				UserID: uuidToString(existing.UserID),
			})
			return
		} else if !errors.Is(mErr, pgx.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "failed to check external identity membership")
			return
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "failed to check external identity binding")
		return
	}

	appURL, urlOK := validAbsoluteAppURL(h.cfg.AppURL)
	if !urlOK {
		writeErrorCode(w, http.StatusServiceUnavailable, "app_url_not_configured", "MULTICA_APP_URL must be configured as an absolute http(s) URL")
		return
	}

	issuedAt, err := qtx.GetExternalIdentityBindClock(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check binding link lifetime")
		return
	}
	latest, err := qtx.GetLatestWorkspaceExternalIdentityBindToken(r.Context(), db.GetLatestWorkspaceExternalIdentityBindTokenParams{
		WorkspaceID: wsUUID,
		Provider:    provider,
		ExternalID:  externalID,
	})
	if err == nil && latest.CreatedAt.Valid {
		elapsed := issuedAt.Time.Sub(latest.CreatedAt.Time)
		if elapsed < ExternalIdentityBindRateLimit {
			retryAfter := int(math.Ceil((ExternalIdentityBindRateLimit - elapsed).Seconds()))
			if retryAfter < 1 {
				retryAfter = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			writeErrorCode(w, http.StatusTooManyRequests, "bind_token_rate_limited", "a binding link was recently issued for this identity; please wait before requesting another")
			return
		}
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "failed to check bind token rate limit")
		return
	}

	rawToken, err := generatePrefixedSecretToken(ExternalIdentityBindTokenPrefix, 32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate bind token")
		return
	}
	expiresAt := issuedAt.Time.Add(ExternalIdentityBindTokenTTL)

	if _, err := qtx.InvalidateUnredeemedExternalIdentityBindTokensBySubject(r.Context(), db.InvalidateUnredeemedExternalIdentityBindTokensBySubjectParams{
		WorkspaceID: wsUUID,
		Provider:    provider,
		ExternalID:  externalID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to invalidate previous bind tokens")
		return
	}

	if _, err := qtx.CreateWorkspaceExternalIdentityBindToken(r.Context(), db.CreateWorkspaceExternalIdentityBindTokenParams{
		TokenHash:      auth.HashToken(rawToken),
		WorkspaceID:    wsUUID,
		ServiceTokenID: tokenUUID,
		Provider:       provider,
		ExternalID:     externalID,
		CreatedAt:      issuedAt,
		ExpiresAt:      pgtype.Timestamptz{Time: expiresAt, Valid: true},
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create bind token")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit bind token")
		return
	}

	bindURL := appURL + "/auth/bind?token=" + url.QueryEscape(rawToken)
	writeJSON(w, http.StatusCreated, CreateExternalIdentityBindTokenResponse{
		Bound:     false,
		BindURL:   bindURL,
		ExpiresAt: expiresAt.UTC().Format(time.RFC3339),
	})
}

// LookupExternalIdentities handles POST /api/workspaces/{id}/external-identities/lookup.
// Service-token only (identities:read). Resolves active workspace members'
// external identities by user_ids or external_ids for one provider so upper
// orchestration layers can map event participants to their own channel IDs.
func (h *Handler) LookupExternalIdentities(w http.ResponseWriter, r *http.Request) {
	wsUUID, _, ok := h.requireServiceTokenWorkspace(w, r)
	if !ok {
		return
	}
	var req LookupExternalIdentitiesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	provider, okProvider := middleware.NormalizeExternalProvider(req.Provider)
	if !okProvider {
		writeError(w, http.StatusBadRequest, "provider must be a valid lowercase identifier")
		return
	}
	hasUsers := len(req.UserIDs) > 0
	hasExternals := len(req.ExternalIDs) > 0
	if hasUsers == hasExternals {
		writeError(w, http.StatusBadRequest, "provide either user_ids or external_ids")
		return
	}

	var rows []db.WorkspaceExternalIdentity
	if hasUsers {
		if len(req.UserIDs) > maxExternalIdentityLookupBatch {
			writeError(w, http.StatusBadRequest, "too many user_ids")
			return
		}
		userUUIDs := make([]pgtype.UUID, 0, len(req.UserIDs))
		for _, raw := range req.UserIDs {
			parsed, okUUID := parseUUIDOrBadRequest(w, strings.TrimSpace(raw), "user_id")
			if !okUUID {
				return
			}
			userUUIDs = append(userUUIDs, parsed)
		}
		var err error
		rows, err = h.Queries.ListWorkspaceExternalIdentitiesByProviderAndUserIDs(r.Context(), db.ListWorkspaceExternalIdentitiesByProviderAndUserIDsParams{
			WorkspaceID: wsUUID,
			Provider:    provider,
			UserIds:     userUUIDs,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to lookup external identities")
			return
		}
	} else {
		if len(req.ExternalIDs) > maxExternalIdentityLookupBatch {
			writeError(w, http.StatusBadRequest, "too many external_ids")
			return
		}
		externalIDs := make([]string, 0, len(req.ExternalIDs))
		for _, raw := range req.ExternalIDs {
			norm, okID := middleware.NormalizeExternalID(raw)
			if !okID {
				writeError(w, http.StatusBadRequest, "invalid external_id")
				return
			}
			externalIDs = append(externalIDs, norm)
		}
		var err error
		rows, err = h.Queries.ListWorkspaceExternalIdentitiesByProviderAndExternalIDs(r.Context(), db.ListWorkspaceExternalIdentitiesByProviderAndExternalIDsParams{
			WorkspaceID: wsUUID,
			Provider:    provider,
			ExternalIds: externalIDs,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to lookup external identities")
			return
		}
	}

	out := make([]ExternalIdentityResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, externalIdentityToResponse(row))
	}
	writeJSON(w, http.StatusOK, LookupExternalIdentitiesResponse{Identities: out})
}

// ListMyExternalIdentities handles GET /api/workspaces/{id}/external-identities/me.
// Human workspace member only.
func (h *Handler) ListMyExternalIdentities(w http.ResponseWriter, r *http.Request) {
	wsUUID, member, ok := h.requireHumanWorkspaceMember(w, r)
	if !ok {
		return
	}
	rows, err := h.Queries.ListWorkspaceExternalIdentitiesByUser(r.Context(), db.ListWorkspaceExternalIdentitiesByUserParams{
		WorkspaceID: wsUUID,
		UserID:      member.UserID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load external identities")
		return
	}
	out := make([]ExternalIdentityResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, externalIdentityToResponse(row))
	}
	writeJSON(w, http.StatusOK, ListMyExternalIdentitiesResponse{Identities: out})
}

// DeleteMyExternalIdentity handles DELETE /api/workspaces/{id}/external-identities/me/{bindingId}.
// Human workspace member only.
func (h *Handler) DeleteMyExternalIdentity(w http.ResponseWriter, r *http.Request) {
	wsUUID, member, ok := h.requireHumanWorkspaceMember(w, r)
	if !ok {
		return
	}
	bindingUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "bindingId"), "binding id")
	if !ok {
		return
	}
	if h.TxStarter == nil {
		writeError(w, http.StatusInternalServerError, "database transaction starter not configured")
		return
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to begin transaction")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	qtx := h.Queries.WithTx(tx)

	binding, err := qtx.GetWorkspaceExternalIdentityByIDAndUser(r.Context(), db.GetWorkspaceExternalIdentityByIDAndUserParams{
		ID: bindingUUID, WorkspaceID: wsUUID, UserID: member.UserID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "external identity binding not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load external identity")
		return
	}
	if err := lockExternalIdentitySubject(r.Context(), qtx, wsUUID, binding.Provider, binding.ExternalID.String); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to lock external identity")
		return
	}
	deleted, err := qtx.DeleteWorkspaceExternalIdentityByIDAndUser(r.Context(), db.DeleteWorkspaceExternalIdentityByIDAndUserParams{
		ID:          bindingUUID,
		WorkspaceID: wsUUID,
		UserID:      member.UserID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "external identity binding not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete external identity")
		return
	}

	if _, err := qtx.InvalidateUnredeemedExternalIdentityBindTokensBySubject(r.Context(), db.InvalidateUnredeemedExternalIdentityBindTokensBySubjectParams{
		WorkspaceID: wsUUID,
		Provider:    deleted.Provider,
		ExternalID:  deleted.ExternalID.String,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to invalidate pending bind tokens")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit unbind")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PreviewExternalIdentityBindToken handles GET /api/external-identities/bind/preview?token=...
// Human actor only. Validates token, active service token, and membership
// without consuming the token.
func (h *Handler) PreviewExternalIdentityBindToken(w http.ResponseWriter, r *http.Request) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "this endpoint is only available to human actors")
		return
	}
	userUUID, ok := parseUUIDOrBadRequest(w, requestUserID(r), "user_id")
	if !ok {
		return
	}
	rawToken := strings.TrimSpace(r.URL.Query().Get("token"))
	if !strings.HasPrefix(rawToken, ExternalIdentityBindTokenPrefix) {
		writeErrorCode(w, http.StatusBadRequest, "invalid_bind_token", "invalid binding token")
		return
	}

	tokenRow, err := h.Queries.GetWorkspaceExternalIdentityBindTokenByHash(r.Context(), auth.HashToken(rawToken))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeErrorCode(w, http.StatusNotFound, "bind_token_not_found", "binding link is invalid or expired")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load binding token")
		return
	}
	if !h.validatePendingBindToken(w, r, h.Queries, tokenRow, userUUID) {
		return
	}

	ws, err := h.Queries.GetWorkspace(r.Context(), tokenRow.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load workspace")
		return
	}

	writeJSON(w, http.StatusOK, PreviewExternalIdentityBindTokenResponse{
		WorkspaceID:   uuidToString(ws.ID),
		WorkspaceName: ws.Name,
		Provider:      tokenRow.Provider,
		ExternalID:    tokenRow.ExternalID,
		ExpiresAt:     timestampToString(tokenRow.ExpiresAt),
	})
}

// RedeemExternalIdentityBindToken handles POST /api/external-identities/bind/redeem.
// Human actor only. Atomically locks and redeems the one-time token and creates
// the workspace_external_identity row.
func (h *Handler) RedeemExternalIdentityBindToken(w http.ResponseWriter, r *http.Request) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "this endpoint is only available to human actors")
		return
	}
	userUUID, ok := parseUUIDOrBadRequest(w, requestUserID(r), "user_id")
	if !ok {
		return
	}
	var req RedeemExternalIdentityBindTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	rawToken := strings.TrimSpace(req.Token)
	if !strings.HasPrefix(rawToken, ExternalIdentityBindTokenPrefix) {
		writeErrorCode(w, http.StatusBadRequest, "invalid_bind_token", "invalid binding token")
		return
	}
	if h.TxStarter == nil {
		writeError(w, http.StatusInternalServerError, "database transaction starter not configured")
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to begin transaction")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	qtx := h.Queries.WithTx(tx)

	tokenRow, err := qtx.GetWorkspaceExternalIdentityBindTokenByHash(r.Context(), auth.HashToken(rawToken))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeErrorCode(w, http.StatusNotFound, "bind_token_not_found", "binding link is invalid or expired")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load binding token")
		return
	}
	if !h.validatePendingBindToken(w, r, qtx, tokenRow, userUUID) {
		return
	}
	if err := lockExternalIdentitySubject(r.Context(), qtx, tokenRow.WorkspaceID, tokenRow.Provider, tokenRow.ExternalID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to lock external identity")
		return
	}

	if _, err := qtx.RedeemWorkspaceExternalIdentityBindToken(r.Context(), db.RedeemWorkspaceExternalIdentityBindTokenParams{
		ID:          tokenRow.ID,
		WorkspaceID: tokenRow.WorkspaceID,
		RedeemedBy:  userUUID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeErrorCode(w, http.StatusGone, "bind_token_expired", "binding link has already been used or expired")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to redeem binding token")
		return
	}

	created, err := qtx.CreateWorkspaceExternalIdentity(r.Context(), db.CreateWorkspaceExternalIdentityParams{
		WorkspaceID: tokenRow.WorkspaceID,
		UserID:      userUUID,
		Provider:    tokenRow.Provider,
		ExternalID:  tokenRow.ExternalID,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &pgErr) && pgErr.Code == "23505") {
			writeErrorCode(w, http.StatusConflict, "external_identity_conflict", "this external account or your Multica account is already bound in this workspace; unbind the existing link in workspace settings first")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create external identity binding")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit binding")
		return
	}

	writeJSON(w, http.StatusOK, externalIdentityToResponse(created))
}

func (h *Handler) validatePendingBindToken(w http.ResponseWriter, r *http.Request, q *db.Queries, row db.WorkspaceExternalIdentityBindToken, userUUID pgtype.UUID) bool {
	if row.RedeemedAt.Valid {
		writeErrorCode(w, http.StatusGone, "bind_token_already_used", "binding link has already been used")
		return false
	}
	now, err := q.GetExternalIdentityBindClock(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check binding link lifetime")
		return false
	}
	if !row.ExpiresAt.Valid || !row.ExpiresAt.Time.After(now.Time) {
		writeErrorCode(w, http.StatusGone, "bind_token_expired", "binding link has expired")
		return false
	}
	if !activeBindTokenIssuer(w, r, q, row.WorkspaceID, row.ServiceTokenID) {
		return false
	}
	if _, err := q.LockExternalIdentityBindMember(r.Context(), db.LockExternalIdentityBindMemberParams{
		UserID:      userUUID,
		WorkspaceID: row.WorkspaceID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeErrorCode(w, http.StatusForbidden, "workspace_membership_required", "you must be a member of this workspace to confirm this binding")
			return false
		}
		writeError(w, http.StatusInternalServerError, "failed to verify workspace membership")
		return false
	}
	return true
}
