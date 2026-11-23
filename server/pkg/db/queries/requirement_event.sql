-- name: AppendRequirementEvent :one
-- Take the workspace lock before the identity default allocates seq. A poller
-- can then advance past a committed row without skipping an older open write.
WITH writer AS MATERIALIZED (
    SELECT pg_advisory_xact_lock(hashtextextended('requirement_event:' || (sqlc.arg(workspace_id)::uuid)::text, 0))
)
INSERT INTO requirement_event (
    workspace_id, requirement_id, actor_type, actor_id, action,
    from_state, to_state, entity_refs, request_id, notifications_managed_externally
)
SELECT @workspace_id::uuid, @requirement_id::uuid, @actor_type::text, sqlc.narg('actor_id')::uuid, @action::text,
       sqlc.narg('from_state')::text, sqlc.narg('to_state')::text, @entity_refs::jsonb, sqlc.narg('request_id')::text,
       @notifications_managed_externally::boolean
FROM writer
RETURNING *;

-- name: GetRequirementEvent :one
SELECT * FROM requirement_event
WHERE id = @id AND workspace_id = @workspace_id;

-- name: GetRequirementEventTarget :one
SELECT sqlc.embed(r), COALESCE(i.status, '')::text AS issue_status,
       COALESCE(s.category, '')::text AS issue_status_category,
       (r.issue_id IS NOT NULL AND i.id IS NULL)::boolean AS issue_deleted
FROM requirement r
LEFT JOIN issue i ON i.id = r.issue_id AND i.workspace_id = r.workspace_id
LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
WHERE r.id = @id AND r.workspace_id = @workspace_id;

-- name: CountRequirementParticipantRevisionEvents :one
SELECT count(DISTINCT entity_refs->>'revision')::bigint
FROM requirement_event
WHERE workspace_id = @workspace_id
  AND requirement_id = @requirement_id
  AND action = 'participants_updated'
  AND (entity_refs->>'revision')::bigint > @after_revision::bigint
  AND (entity_refs->>'revision')::bigint <= @current_revision::bigint;

-- name: ListRequirementEventsAfterSeq :many
SELECT *
FROM requirement_event
WHERE workspace_id = sqlc.arg('workspace_id')
  AND seq > sqlc.arg('after_seq')::bigint
  AND (sqlc.narg('requirement_id')::uuid IS NULL OR requirement_id = sqlc.narg('requirement_id')::uuid)
  AND (cardinality(sqlc.arg('actions')::text[]) = 0 OR action = ANY(sqlc.arg('actions')::text[]))
ORDER BY seq ASC
LIMIT sqlc.arg('page_limit');

-- name: ListRequirementEventsAfterSeqForParticipant :many
SELECT re.*
FROM requirement_event AS re
WHERE re.workspace_id = sqlc.arg('workspace_id')
  AND re.seq > sqlc.arg('after_seq')::bigint
  AND (sqlc.narg('requirement_id')::uuid IS NULL OR re.requirement_id = sqlc.narg('requirement_id')::uuid)
  AND (cardinality(sqlc.arg('actions')::text[]) = 0 OR re.action = ANY(sqlc.arg('actions')::text[]))
  AND EXISTS (
      SELECT 1
      FROM requirement_participant AS rp
      WHERE rp.workspace_id = re.workspace_id
        AND rp.requirement_id = re.requirement_id
        AND rp.user_id = sqlc.arg('user_id')
  )
ORDER BY re.seq ASC
LIMIT sqlc.arg('page_limit');
