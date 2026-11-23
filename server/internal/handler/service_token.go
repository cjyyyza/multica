package handler

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const maxServiceTokenNameRunes = 120

type WorkspaceServiceTokenResponse struct {
	ID          string   `json:"id"`
	WorkspaceID string   `json:"workspace_id"`
	Name        string   `json:"name"`
	Scopes      []string `json:"scopes"`
	TokenPrefix string   `json:"token_prefix"`
	CreatedBy   string   `json:"created_by"`
	CreatedAt   string   `json:"created_at"`
	LastUsedAt  *string  `json:"last_used_at"`
	RevokedAt   *string  `json:"revoked_at"`
}

type ListWorkspaceServiceTokensResponse struct {
	Tokens []WorkspaceServiceTokenResponse `json:"tokens"`
}

type CreateWorkspaceServiceTokenRequest struct {
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
}

type CreateWorkspaceServiceTokenResponse struct {
	Token        string                        `json:"token"`
	ServiceToken WorkspaceServiceTokenResponse `json:"service_token"`
}

func workspaceServiceTokenToResponse(row db.WorkspaceServiceToken) WorkspaceServiceTokenResponse {
	scopes := make([]string, len(row.Scopes))
	copy(scopes, row.Scopes)
	return WorkspaceServiceTokenResponse{
		ID:          uuidToString(row.ID),
		WorkspaceID: uuidToString(row.WorkspaceID),
		Name:        row.Name,
		Scopes:      scopes,
		TokenPrefix: row.TokenPrefix,
		CreatedBy:   uuidToString(row.CreatedBy),
		CreatedAt:   timestampToString(row.CreatedAt),
		LastUsedAt:  timestampToPtr(row.LastUsedAt),
		RevokedAt:   timestampToPtr(row.RevokedAt),
	}
}

func generatePrefixedSecretToken(prefix string, randomBytes int) (string, error) {
	buf := make([]byte, randomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

func (h *Handler) requireHumanWorkspaceMember(w http.ResponseWriter, r *http.Request) (pgtype.UUID, db.Member, bool) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "this endpoint is only available to human actors")
		return pgtype.UUID{}, db.Member{}, false
	}
	wsID := workspaceIDFromURL(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, wsID, "workspace id")
	if !ok {
		return pgtype.UUID{}, db.Member{}, false
	}
	member, ok := h.workspaceMember(w, r, uuidToString(wsUUID))
	if !ok {
		return pgtype.UUID{}, db.Member{}, false
	}
	return wsUUID, member, true
}

func (h *Handler) requireHumanWorkspaceAdmin(w http.ResponseWriter, r *http.Request) (pgtype.UUID, db.Member, bool) {
	wsUUID, member, ok := h.requireHumanWorkspaceMember(w, r)
	if !ok {
		return pgtype.UUID{}, db.Member{}, false
	}
	if !roleAllowed(member.Role, "owner", "admin") {
		writeError(w, http.StatusForbidden, "insufficient permissions")
		return pgtype.UUID{}, db.Member{}, false
	}
	return wsUUID, member, true
}

// ListWorkspaceServiceTokens handles GET /api/workspaces/{id}/service-tokens.
// Owner/admin + human actor only. Returns metadata without hashes or secrets.
func (h *Handler) ListWorkspaceServiceTokens(w http.ResponseWriter, r *http.Request) {
	wsUUID, _, ok := h.requireHumanWorkspaceAdmin(w, r)
	if !ok {
		return
	}
	rows, err := h.Queries.ListWorkspaceServiceTokensByWorkspace(r.Context(), wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list service tokens")
		return
	}
	tokens := make([]WorkspaceServiceTokenResponse, 0, len(rows))
	for _, row := range rows {
		tokens = append(tokens, workspaceServiceTokenToResponse(row))
	}
	writeJSON(w, http.StatusOK, ListWorkspaceServiceTokensResponse{Tokens: tokens})
}

// CreateWorkspaceServiceToken handles POST /api/workspaces/{id}/service-tokens.
// Owner/admin + human actor only. Returns the plaintext mst_ secret once.
func (h *Handler) CreateWorkspaceServiceToken(w http.ResponseWriter, r *http.Request) {
	wsUUID, member, ok := h.requireHumanWorkspaceAdmin(w, r)
	if !ok {
		return
	}
	var req CreateWorkspaceServiceTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if utf8.RuneCountInString(name) > maxServiceTokenNameRunes {
		writeError(w, http.StatusBadRequest, "name is too long")
		return
	}
	scopes, scopesOK := middleware.NormalizeServiceTokenScopes(req.Scopes)
	if !scopesOK {
		writeError(w, http.StatusBadRequest, "select at least one valid service token scope")
		return
	}

	rawToken, err := generatePrefixedSecretToken(middleware.ServiceTokenPrefix, 32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate service token")
		return
	}
	prefix := rawToken
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}

	row, err := h.Queries.CreateWorkspaceServiceToken(r.Context(), db.CreateWorkspaceServiceTokenParams{
		WorkspaceID: wsUUID,
		Name:        name,
		Scopes:      scopes,
		TokenHash:   auth.HashToken(rawToken),
		TokenPrefix: prefix,
		CreatedBy:   member.UserID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create service token")
		return
	}

	writeJSON(w, http.StatusCreated, CreateWorkspaceServiceTokenResponse{
		Token:        rawToken,
		ServiceToken: workspaceServiceTokenToResponse(row),
	})
}

// RevokeWorkspaceServiceToken handles DELETE /api/workspaces/{id}/service-tokens/{tokenId}.
// Owner/admin + human actor only. Revokes the token and invalidates all
// unredeemed external-identity bind tokens minted by it in one transaction.
func (h *Handler) RevokeWorkspaceServiceToken(w http.ResponseWriter, r *http.Request) {
	wsUUID, _, ok := h.requireHumanWorkspaceAdmin(w, r)
	if !ok {
		return
	}
	tokenUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "tokenId"), "token id")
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

	if _, err := qtx.RevokeWorkspaceServiceTokenByIDAndWorkspace(r.Context(), db.RevokeWorkspaceServiceTokenByIDAndWorkspaceParams{
		ID:          tokenUUID,
		WorkspaceID: wsUUID,
	}); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "failed to revoke service token")
			return
		}
		if _, getErr := qtx.GetWorkspaceServiceTokenByIDAndWorkspace(r.Context(), db.GetWorkspaceServiceTokenByIDAndWorkspaceParams{
			ID:          tokenUUID,
			WorkspaceID: wsUUID,
		}); getErr != nil {
			if errors.Is(getErr, pgx.ErrNoRows) {
				writeError(w, http.StatusNotFound, "service token not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to load service token")
			return
		}
	}

	if _, err := qtx.InvalidateUnredeemedExternalIdentityBindTokensByServiceToken(r.Context(), db.InvalidateUnredeemedExternalIdentityBindTokensByServiceTokenParams{
		WorkspaceID:    wsUUID,
		ServiceTokenID: tokenUUID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to invalidate bind tokens")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit token revocation")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
