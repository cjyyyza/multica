package service

import (
	"fmt"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type RequirementSummary struct {
	ID            string  `json:"id"`
	WorkspaceID   string  `json:"workspaceId"`
	Revision      int64   `json:"revision"`
	State         string  `json:"state"`
	IntakeState   string  `json:"intakeState"`
	SourceHost    string  `json:"sourceHost"`
	SourceKind    string  `json:"sourceKind"`
	ExternalID    string  `json:"externalId"`
	Title         string  `json:"title"`
	RequesterID   string  `json:"requesterId"`
	AgentID       *string `json:"agentId"`
	SquadID       *string `json:"squadId"`
	ProjectID     *string `json:"projectId"`
	ChatSessionID *string `json:"chatSessionId"`
	IssueID       *string `json:"issueId"`
	IssueDeleted  bool    `json:"issueDeleted"`
	CreatedAt     string  `json:"createdAt"`
	UpdatedAt     string  `json:"updatedAt"`
}

func RequirementSummaryForRow(row db.ListRequirementsForParticipantRow) (RequirementSummary, error) {
	state, err := CurrentRequirementState(row.IntakeState, row.IssueStatus, row.IssueStatusCategory,
		row.IssueID.Valid && !row.IssueDeleted, row.CancelledAt.Valid || row.IssueDeleted)
	if err != nil {
		return RequirementSummary{}, err
	}
	return RequirementSummary{
		ID: util.UUIDToString(row.ID), WorkspaceID: util.UUIDToString(row.WorkspaceID), Revision: row.Revision,
		State: state, IntakeState: row.IntakeState, SourceHost: row.SourceHost, SourceKind: row.SourceKind,
		ExternalID: row.ExternalID, Title: row.Title, RequesterID: util.UUIDToString(row.RequesterID),
		AgentID: requirementUUIDPtr(row.AgentID), SquadID: requirementStringPtr(row.SquadID),
		ProjectID: requirementUUIDPtr(row.ProjectID), ChatSessionID: requirementUUIDPtr(row.ChatSessionID),
		IssueID: requirementUUIDPtr(row.IssueID), IssueDeleted: row.IssueDeleted,
		CreatedAt: requirementTime(row.CreatedAt), UpdatedAt: requirementTime(row.UpdatedAt),
	}, nil
}

// CurrentRequirementState projects a joined issue and its workspace status for read APIs.
func CurrentRequirementState(intakeState, issueStatus, category string, hasIssue, cancelled bool) (string, error) {
	state := intakeState
	if hasIssue {
		var ok bool
		state, ok = RequirementStateForIssue(issueStatus, category)
		if !ok {
			return "", fmt.Errorf("unknown requirement issue status %q", issueStatus)
		}
	}
	if cancelled {
		return "cancelled", nil
	}
	return state, nil
}
