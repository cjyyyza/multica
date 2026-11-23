// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseWithFallback } from "../api/schema";
import {
  CreateWorkspaceServiceTokenResponseSchema,
  EMPTY_CREATE_WORKSPACE_SERVICE_TOKEN_RESPONSE,
  EMPTY_EXTERNAL_IDENTITY,
  EMPTY_LIST_MY_EXTERNAL_IDENTITIES_RESPONSE,
  EMPTY_LIST_WORKSPACE_SERVICE_TOKENS_RESPONSE,
  EMPTY_PREVIEW_EXTERNAL_IDENTITY_BIND_TOKEN_RESPONSE,
  ExternalIdentitySchema,
  ListMyExternalIdentitiesResponseSchema,
  ListWorkspaceServiceTokensResponseSchema,
  PreviewExternalIdentityBindTokenResponseSchema,
} from "../api/schemas";

describe("service token & external identity schemas", () => {
  it("parses workspace service token list with defaults and extra fields", () => {
    const parsed = parseWithFallback(
      {
        tokens: [
          {
            id: "tok-1",
            workspace_id: "ws-1",
            name: "Automation",
            scopes: ["events:read"],
            token_prefix: "mst_12345678",
            created_by: "user-1",
            created_at: "2026-11-23T00:00:00Z",
            future_field: true,
          },
        ],
      },
      ListWorkspaceServiceTokensResponseSchema,
      EMPTY_LIST_WORKSPACE_SERVICE_TOKENS_RESPONSE,
      { endpoint: "GET /api/workspaces/:id/service-tokens" },
    );
    expect(parsed.tokens).toHaveLength(1);
    expect(parsed.tokens[0]?.last_used_at).toBeNull();
    expect(parsed.tokens[0]?.revoked_at).toBeNull();
  });

  it("falls back cleanly on malformed payloads", () => {
    const badList = parseWithFallback(
      "not-an-object",
      ListWorkspaceServiceTokensResponseSchema,
      EMPTY_LIST_WORKSPACE_SERVICE_TOKENS_RESPONSE,
      { endpoint: "GET /api/workspaces/:id/service-tokens" },
    );
    expect(badList.tokens).toEqual([]);

    const badCreate = parseWithFallback(
      null,
      CreateWorkspaceServiceTokenResponseSchema,
      EMPTY_CREATE_WORKSPACE_SERVICE_TOKEN_RESPONSE,
      { endpoint: "POST /api/workspaces/:id/service-tokens" },
    );
    expect(badCreate.token).toBe("");

    const badIdentities = parseWithFallback(
      { identities: "oops" },
      ListMyExternalIdentitiesResponseSchema,
      EMPTY_LIST_MY_EXTERNAL_IDENTITIES_RESPONSE,
      { endpoint: "GET /api/workspaces/:id/external-identities/me" },
    );
    expect(badIdentities.identities).toEqual([]);

    const badPreview = parseWithFallback(
      123,
      PreviewExternalIdentityBindTokenResponseSchema,
      EMPTY_PREVIEW_EXTERNAL_IDENTITY_BIND_TOKEN_RESPONSE,
      { endpoint: "GET /api/external-identities/bind/preview" },
    );
    expect(badPreview.workspace_id).toBe("");

    const badRedeem = parseWithFallback(
      {},
      ExternalIdentitySchema,
      EMPTY_EXTERNAL_IDENTITY,
      { endpoint: "POST /api/external-identities/bind/redeem" },
    );
    expect(badRedeem.id).toBe("");
  });
});
