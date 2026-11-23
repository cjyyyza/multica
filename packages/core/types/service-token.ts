export interface WorkspaceServiceToken {
  id: string;
  workspace_id: string;
  name: string;
  scopes: string[];
  token_prefix: string;
  created_by: string;
  created_at: string;
  last_used_at: string | null;
  revoked_at: string | null;
}

export interface ListWorkspaceServiceTokensResponse {
  tokens: WorkspaceServiceToken[];
}

export interface CreateWorkspaceServiceTokenRequest {
  name: string;
  scopes: string[];
}

export interface CreateWorkspaceServiceTokenResponse {
  token: string;
  service_token: WorkspaceServiceToken;
}

export interface ExternalIdentity {
  id: string;
  workspace_id: string;
  user_id: string;
  provider: string;
  external_id: string;
  bound_at: string;
  updated_at: string;
}

export interface ListMyExternalIdentitiesResponse {
  identities: ExternalIdentity[];
}

export interface PreviewExternalIdentityBindTokenResponse {
  workspace_id: string;
  workspace_name: string;
  provider: string;
  external_id: string;
  expires_at: string;
}
