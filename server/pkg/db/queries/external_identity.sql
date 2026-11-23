-- Generic per-workspace external identity bindings and one-time confirmation tokens.

-- name: LockExternalIdentitySubject :exec
-- The first link has no row to lock. Serialize issue, redeem and unlink by
-- the same logical subject, including requests made by different integrations.
SELECT pg_advisory_xact_lock(hashtextextended(
    'external_identity:' || sqlc.arg('workspace_id')::uuid::text || ':' ||
    sqlc.arg('provider')::text || ':' || sqlc.arg('external_id')::text, 0));

-- name: GetExternalIdentityBindClock :one
SELECT clock_timestamp()::timestamptz AS bind_time;

-- name: LockExternalIdentityBindMember :one
-- Member removal locks this row FOR UPDATE before sweeping external identities.
SELECT id FROM member
WHERE workspace_id = sqlc.arg('workspace_id') AND user_id = sqlc.arg('user_id')
FOR KEY SHARE;

-- name: CreateWorkspaceExternalIdentity :one
INSERT INTO workspace_external_identity (
    workspace_id, user_id, provider, external_id
) VALUES (
    sqlc.arg('workspace_id'),
    sqlc.arg('user_id'),
    sqlc.arg('provider'),
    sqlc.arg('external_id')::text
)
ON CONFLICT (workspace_id, provider, user_id) DO UPDATE
SET external_id = EXCLUDED.external_id, updated_at = statement_timestamp()
WHERE workspace_external_identity.external_id IS NULL
RETURNING *;

-- name: GetWorkspaceExternalIdentityByExternalID :one
SELECT * FROM workspace_external_identity
WHERE workspace_id = sqlc.arg('workspace_id')
  AND provider = sqlc.arg('provider')
  AND external_id = sqlc.arg('external_id')::text;

-- name: GetWorkspaceExternalIdentityByUser :one
SELECT * FROM workspace_external_identity
WHERE workspace_id = sqlc.arg('workspace_id')
  AND provider = sqlc.arg('provider')
  AND user_id = sqlc.arg('user_id')
  AND external_id IS NOT NULL;

-- name: GetWorkspaceExternalIdentityByIDAndUser :one
SELECT * FROM workspace_external_identity
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id') AND user_id = sqlc.arg('user_id')
  AND external_id IS NOT NULL;

-- name: ListWorkspaceExternalIdentitiesByUser :many
SELECT * FROM workspace_external_identity
WHERE workspace_id = sqlc.arg('workspace_id')
  AND user_id = sqlc.arg('user_id')
  AND external_id IS NOT NULL
ORDER BY provider ASC, bound_at DESC, id DESC;

-- name: ListWorkspaceExternalIdentitiesByProviderAndUserIDs :many
SELECT wei.*
FROM workspace_external_identity AS wei
INNER JOIN member AS m
    ON m.workspace_id = wei.workspace_id
   AND m.user_id = wei.user_id
WHERE wei.workspace_id = sqlc.arg('workspace_id')
  AND wei.provider = sqlc.arg('provider')
  AND wei.external_id IS NOT NULL
  AND wei.user_id = ANY(sqlc.arg('user_ids')::uuid[])
ORDER BY wei.bound_at ASC, wei.id ASC;

-- name: ListWorkspaceExternalIdentitiesByProviderAndExternalIDs :many
SELECT wei.*
FROM workspace_external_identity AS wei
INNER JOIN member AS m
    ON m.workspace_id = wei.workspace_id
   AND m.user_id = wei.user_id
WHERE wei.workspace_id = sqlc.arg('workspace_id')
  AND wei.provider = sqlc.arg('provider')
  AND wei.external_id = ANY(sqlc.arg('external_ids')::text[])
ORDER BY wei.bound_at ASC, wei.id ASC;

-- name: DeleteWorkspaceExternalIdentityByIDAndUser :one
DELETE FROM workspace_external_identity
WHERE id = sqlc.arg('id')
  AND workspace_id = sqlc.arg('workspace_id')
  AND user_id = sqlc.arg('user_id')
  AND external_id IS NOT NULL
RETURNING *;

-- name: DeleteWorkspaceExternalIdentitiesByWorkspaceAndUser :many
DELETE FROM workspace_external_identity
WHERE workspace_id = sqlc.arg('workspace_id')
  AND user_id = sqlc.arg('user_id')
RETURNING *;

-- name: CreateWorkspaceExternalIdentityBindToken :one
INSERT INTO workspace_external_identity_bind_token (
    token_hash, workspace_id, service_token_id, provider, external_id, created_at, expires_at
) VALUES (
    sqlc.arg('token_hash'),
    sqlc.arg('workspace_id'),
    sqlc.arg('service_token_id'),
    sqlc.arg('provider'),
    sqlc.arg('external_id'),
    sqlc.arg('created_at'),
    sqlc.arg('expires_at')
)
RETURNING *;

-- name: GetWorkspaceExternalIdentityBindTokenByHash :one
SELECT * FROM workspace_external_identity_bind_token
WHERE token_hash = sqlc.arg('token_hash');

-- name: GetLatestWorkspaceExternalIdentityBindToken :one
SELECT * FROM workspace_external_identity_bind_token
WHERE workspace_id = sqlc.arg('workspace_id')
  AND provider = sqlc.arg('provider')
  AND external_id = sqlc.arg('external_id')
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- name: InvalidateUnredeemedExternalIdentityBindTokensBySubject :execrows
UPDATE workspace_external_identity_bind_token
SET expires_at = LEAST(expires_at, now())
WHERE workspace_id = sqlc.arg('workspace_id')
  AND provider = sqlc.arg('provider')
  AND external_id = sqlc.arg('external_id')
  AND redeemed_at IS NULL
  AND expires_at > now();

-- name: InvalidateUnredeemedExternalIdentityBindTokensByServiceToken :execrows
UPDATE workspace_external_identity_bind_token
SET expires_at = LEAST(expires_at, now())
WHERE workspace_id = sqlc.arg('workspace_id')
  AND service_token_id = sqlc.arg('service_token_id')
  AND redeemed_at IS NULL
  AND expires_at > now();

-- name: RedeemWorkspaceExternalIdentityBindToken :one
UPDATE workspace_external_identity_bind_token
SET redeemed_at = statement_timestamp(),
    redeemed_by = sqlc.arg('redeemed_by')
WHERE id = sqlc.arg('id')
  AND workspace_id = sqlc.arg('workspace_id')
  AND redeemed_at IS NULL
  AND expires_at > statement_timestamp()
RETURNING *;
