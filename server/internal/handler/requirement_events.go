package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	defaultRequirementEventsLimit = 50
	maxRequirementEventsLimit     = 100
)

type RequirementEventParticipant struct {
	UserID string   `json:"user_id"`
	Roles  []string `json:"roles"`
}

type RequirementEventTarget struct {
	ID            string  `json:"id"`
	ExternalRef   string  `json:"external_ref"`
	State         string  `json:"state"`
	Revision      int64   `json:"revision"`
	RequesterID   string  `json:"requester_id"`
	ChatSessionID *string `json:"chat_session_id,omitempty"`
	IssueID       *string `json:"issue_id,omitempty"`
	ChatURL       string  `json:"chat_url,omitempty"`
	IssueURL      string  `json:"issue_url,omitempty"`
}

type RequirementEventItem struct {
	NotificationsManagedExternally bool                          `json:"notifications_managed_externally"`
	Seq                            int64                         `json:"seq"`
	ID                             string                        `json:"id"`
	WorkspaceID                    string                        `json:"workspace_id"`
	RequirementID                  string                        `json:"requirement_id"`
	Action                         string                        `json:"action"`
	FromState                      *string                       `json:"from_state,omitempty"`
	ToState                        *string                       `json:"to_state,omitempty"`
	ActorType                      string                        `json:"actor_type"`
	ActorID                        *string                       `json:"actor_id,omitempty"`
	EntityRefs                     json.RawMessage               `json:"entity_refs"`
	Requirement                    *RequirementEventTarget       `json:"requirement,omitempty"`
	Participants                   []RequirementEventParticipant `json:"participants,omitempty"`
	CreatedAt                      string                        `json:"created_at"`
}

type ListRequirementEventsResponse struct {
	Events     []RequirementEventItem `json:"events"`
	NextCursor string                 `json:"next_cursor"`
	HasMore    bool                   `json:"has_more"`
}

// ListRequirementEvents handles GET /api/workspaces/{id}/events/requirements.
// Supports both verified mst_ service tokens (scope events:read) and human
// workspace members. Returns an append-only, cursor-ordered stream of
// requirement lifecycle events so multiple independent upper-layer consumers
// can maintain their own cursors without contending for a shared queue.
func (h *Handler) ListRequirementEvents(w http.ResponseWriter, r *http.Request) {
	isServiceToken := r.Header.Get("X-Actor-Source") == middleware.ActorSourceServiceToken

	var wsUUID pgtype.UUID
	var humanUserUUID pgtype.UUID
	if isServiceToken {
		var ok bool
		wsUUID, _, ok = h.requireServiceTokenWorkspace(w, r)
		if !ok {
			return
		}
	} else {
		var member db.Member
		var ok bool
		wsUUID, member, ok = h.requireHumanWorkspaceMember(w, r)
		if !ok {
			return
		}
		humanUserUUID = member.UserID
	}

	var afterSeq int64
	if rawAfter := strings.TrimSpace(r.URL.Query().Get("after")); rawAfter != "" {
		parsed, err := strconv.ParseInt(rawAfter, 10, 64)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, "invalid after cursor")
			return
		}
		afterSeq = parsed
	}

	limit := defaultRequirementEventsLimit
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > maxRequirementEventsLimit {
			writeError(w, http.StatusBadRequest, "invalid limit")
			return
		}
		limit = parsed
	}

	var reqIDFilter pgtype.UUID
	if rawReqID := strings.TrimSpace(r.URL.Query().Get("requirement_id")); rawReqID != "" {
		parsed, ok := parseUUIDOrBadRequest(w, rawReqID, "requirement_id")
		if !ok {
			return
		}
		reqIDFilter = parsed
	}

	var actions []string
	if rawActions := strings.TrimSpace(r.URL.Query().Get("actions")); rawActions != "" {
		for _, part := range strings.Split(rawActions, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				actions = append(actions, trimmed)
			}
		}
	}
	if actions == nil {
		actions = []string{}
	}

	var rows []db.RequirementEvent
	var err error
	if isServiceToken {
		rows, err = h.Queries.ListRequirementEventsAfterSeq(r.Context(), db.ListRequirementEventsAfterSeqParams{
			WorkspaceID:   wsUUID,
			AfterSeq:      afterSeq,
			RequirementID: reqIDFilter,
			Actions:       actions,
			PageLimit:     int32(limit + 1),
		})
	} else {
		rows, err = h.Queries.ListRequirementEventsAfterSeqForParticipant(r.Context(), db.ListRequirementEventsAfterSeqForParticipantParams{
			WorkspaceID:   wsUUID,
			AfterSeq:      afterSeq,
			RequirementID: reqIDFilter,
			Actions:       actions,
			UserID:        humanUserUUID,
			PageLimit:     int32(limit + 1),
		})
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list requirement events")
		return
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}

	wsSlug := ""
	if ws, wsErr := h.Queries.GetWorkspace(r.Context(), wsUUID); wsErr == nil {
		wsSlug = ws.Slug
	}
	appURL, _ := validAbsoluteAppURL(h.cfg.AppURL)

	reqCache := make(map[string]*RequirementEventTarget)
	partCache := make(map[string][]RequirementEventParticipant)

	items := make([]RequirementEventItem, 0, len(rows))
	nextCursor := strconv.FormatInt(afterSeq, 10)
	for _, row := range rows {
		reqIDStr := uuidToString(row.RequirementID)
		target, cached := reqCache[reqIDStr]
		if !cached {
			reqRow, reqErr := h.Queries.GetRequirementEventTarget(r.Context(), db.GetRequirementEventTargetParams{
				ID:          row.RequirementID,
				WorkspaceID: wsUUID,
			})
			if reqErr == nil {
				req := reqRow.Requirement
				state, err := service.CurrentRequirementState(req.IntakeState, reqRow.IssueStatus, reqRow.IssueStatusCategory,
					req.IssueID.Valid && !reqRow.IssueDeleted, req.CancelledAt.Valid || reqRow.IssueDeleted)
				if err != nil {
					writeError(w, http.StatusInternalServerError, "failed to resolve requirement state")
					return
				}
				target = buildRequirementEventTarget(req, state, appURL, wsSlug)
			} else if !errors.Is(reqErr, pgx.ErrNoRows) {
				writeError(w, http.StatusInternalServerError, "failed to load requirement metadata")
				return
			}
			reqCache[reqIDStr] = target

			pRows, pErr := h.Queries.ListRequirementParticipants(r.Context(), db.ListRequirementParticipantsParams{
				WorkspaceID:   wsUUID,
				RequirementID: row.RequirementID,
			})
			if pErr == nil {
				partCache[reqIDStr] = groupEventParticipants(pRows)
			} else {
				writeError(w, http.StatusInternalServerError, "failed to load requirement participants")
				return
			}
		}

		refs := json.RawMessage("{}")
		if len(row.EntityRefs) > 0 {
			refs = json.RawMessage(row.EntityRefs)
		}
		item := RequirementEventItem{
			NotificationsManagedExternally: row.NotificationsManagedExternally,
			Seq:                            row.Seq,
			ID:                             uuidToString(row.ID),
			WorkspaceID:                    uuidToString(row.WorkspaceID),
			RequirementID:                  reqIDStr,
			Action:                         row.Action,
			FromState:                      textToPtr(row.FromState),
			ToState:                        textToPtr(row.ToState),
			ActorType:                      row.ActorType,
			ActorID:                        uuidToPtr(row.ActorID),
			EntityRefs:                     refs,
			Requirement:                    target,
			Participants:                   partCache[reqIDStr],
			CreatedAt:                      timestampToString(row.CreatedAt),
		}
		items = append(items, item)
		nextCursor = strconv.FormatInt(row.Seq, 10)
	}

	writeJSON(w, http.StatusOK, ListRequirementEventsResponse{
		Events:     items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	})
}

func buildRequirementEventTarget(row db.Requirement, state, appURL, wsSlug string) *RequirementEventTarget {
	reqID := util.UUIDToString(row.ID)
	target := &RequirementEventTarget{
		ID:            reqID,
		ExternalRef:   row.ExternalID,
		State:         state,
		Revision:      row.Revision,
		RequesterID:   util.UUIDToString(row.RequesterID),
		ChatSessionID: uuidToPtr(row.ChatSessionID),
		IssueID:       uuidToPtr(row.IssueID),
	}
	if appURL != "" && wsSlug != "" {
		escapedSlug := url.PathEscape(wsSlug)
		target.ChatURL = appURL + "/" + escapedSlug + "/chat?requirement=" + url.QueryEscape(reqID)
		if row.IssueID.Valid {
			target.IssueURL = appURL + "/" + escapedSlug + "/issues/" + url.PathEscape(util.UUIDToString(row.IssueID))
		}
	}
	return target
}

func groupEventParticipants(rows []db.RequirementParticipant) []RequirementEventParticipant {
	byUser := make(map[string][]string)
	for _, r := range rows {
		uid := util.UUIDToString(r.UserID)
		byUser[uid] = append(byUser[uid], r.Role)
	}
	uids := make([]string, 0, len(byUser))
	for uid := range byUser {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	out := make([]RequirementEventParticipant, 0, len(uids))
	for _, uid := range uids {
		roles := byUser[uid]
		sort.Strings(roles)
		out = append(out, RequirementEventParticipant{
			UserID: uid,
			Roles:  roles,
		})
	}
	return out
}
