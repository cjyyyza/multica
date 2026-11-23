-- Workspace-scoped service tokens (mst_).

-- name: CreateWorkspaceServiceToken :one
INSERT INTO workspace_service_token (
    workspace_id, name, scopes, token_hash, token_prefix, created_by
) VALUES (
    sqlc.arg('workspace_id'),
    sqlc.arg('name'),
    sqlc.arg('scopes')::text[],
    sqlc.arg('token_hash'),
    sqlc.arg('token_prefix'),
    sqlc.arg('created_by')
)
RETURNING *;

-- name: ListWorkspaceServiceTokensByWorkspace :many
SELECT * FROM workspace_service_token
WHERE workspace_id = sqlc.arg('workspace_id')
ORDER BY created_at DESC, id DESC;

-- name: GetWorkspaceServiceTokenByIDAndWorkspace :one
SELECT * FROM workspace_service_token
WHERE id = sqlc.arg('id')
  AND workspace_id = sqlc.arg('workspace_id');

-- name: GetActiveWorkspaceServiceTokenByHash :one
SELECT * FROM workspace_service_token
WHERE token_hash = sqlc.arg('token_hash')
  AND revoked_at IS NULL;

-- name: GetActiveWorkspaceServiceTokenByID :one
-- Bind transactions hold the issuer active until they finish; revocation takes
-- the conflicting row lock before invalidating that issuer's pending links.
SELECT * FROM workspace_service_token
WHERE id = sqlc.arg('id')
  AND workspace_id = sqlc.arg('workspace_id')
  AND revoked_at IS NULL
FOR SHARE;

-- name: TouchWorkspaceServiceTokenLastUsed :exec
UPDATE workspace_service_token
SET last_used_at = now()
WHERE id = sqlc.arg('id')
  AND revoked_at IS NULL;

-- name: RevokeWorkspaceServiceTokenByIDAndWorkspace :one
UPDATE workspace_service_token
SET revoked_at = now()
WHERE id = sqlc.arg('id')
  AND workspace_id = sqlc.arg('workspace_id')
  AND revoked_at IS NULL
RETURNING *;
