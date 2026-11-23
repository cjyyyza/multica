import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

export const serviceTokenKeys = {
  all: (wsId: string) => ["service-tokens", wsId] as const,
  tokens: (wsId: string) => ["service-tokens", wsId, "list"] as const,
  myExternalIdentities: (wsId: string) => ["external-identities", wsId, "me"] as const,
};

export function workspaceServiceTokensOptions(wsId: string) {
  return queryOptions({
    queryKey: serviceTokenKeys.tokens(wsId),
    queryFn: () => api.listWorkspaceServiceTokens(wsId),
    enabled: Boolean(wsId),
  });
}

export function myExternalIdentitiesOptions(wsId: string) {
  return queryOptions({
    queryKey: serviceTokenKeys.myExternalIdentities(wsId),
    queryFn: () => api.listMyExternalIdentities(wsId),
    enabled: Boolean(wsId),
  });
}
