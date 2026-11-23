import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { CreateWorkspaceServiceTokenRequest } from "../types";
import { serviceTokenKeys } from "./queries";

export function useCreateWorkspaceServiceToken(wsId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: CreateWorkspaceServiceTokenRequest) =>
      api.createWorkspaceServiceToken(wsId, body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: serviceTokenKeys.tokens(wsId) });
    },
  });
}

export function useRevokeWorkspaceServiceToken(wsId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (tokenId: string) => api.revokeWorkspaceServiceToken(wsId, tokenId),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: serviceTokenKeys.tokens(wsId) });
    },
  });
}

export function useDeleteMyExternalIdentity(wsId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (bindingId: string) => api.deleteMyExternalIdentity(wsId, bindingId),
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: serviceTokenKeys.myExternalIdentities(wsId),
      });
    },
  });
}
