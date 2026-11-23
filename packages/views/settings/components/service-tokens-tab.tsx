"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Check, Copy, Trash2 } from "@multica/ui/icons";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Badge } from "@multica/ui/components/ui/badge";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { copyText } from "@multica/ui/lib/clipboard";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import {
  myExternalIdentitiesOptions,
  useCreateWorkspaceServiceToken,
  useDeleteMyExternalIdentity,
  useRevokeWorkspaceServiceToken,
  workspaceServiceTokensOptions,
} from "@multica/core/service-tokens";
import { useT } from "../../i18n";
import { SettingsCard, SettingsRow, SettingsSection, SettingsTab } from "./settings-layout";

export function ServiceTokensTab() {
  const { t } = useT("settings");
  const wsId = useWorkspaceId();
  const { role } = useCurrentMember(wsId);
  const isAdmin = role === "owner" || role === "admin";

  const [tokenName, setTokenName] = useState("");
  const [scopes, setScopes] = useState<string[]>([]);
  const [createdSecret, setCreatedSecret] = useState<string | null>(null);
  const [copyStatus, setCopyStatus] = useState<"idle" | "copied" | "failed">("idle");
  const [revokeTokenId, setRevokeTokenId] = useState<string | null>(null);
  const [unbindId, setUnbindId] = useState<string | null>(null);

  const tokensQuery = useQuery({
    ...workspaceServiceTokensOptions(wsId),
    enabled: Boolean(wsId) && isAdmin,
  });

  const identitiesQuery = useQuery(myExternalIdentitiesOptions(wsId));

  const createToken = useCreateWorkspaceServiceToken(wsId);
  const revokeToken = useRevokeWorkspaceServiceToken(wsId);
  const deleteIdentity = useDeleteMyExternalIdentity(wsId);

  const scopeLabels = {
    "identities:bind": t(($) => $.service_tokens.scopes.bind_identities),
    "identities:read": t(($) => $.service_tokens.scopes.read_identities),
    "agents:read": t(($) => $.service_tokens.scopes.read_agents),
    "requirements:read": t(($) => $.service_tokens.scopes.read_requirements),
    "requirements:write": t(($) => $.service_tokens.scopes.create_requirements),
    "events:read": t(($) => $.service_tokens.scopes.read_events),
  };

  const handleCreate = () => {
    const trimmed = tokenName.trim();
    if (!trimmed || scopes.length === 0 || createToken.isPending) return;
    const failedMessage = t(($) => $.service_tokens.toast_create_failed);
    void createToken.mutateAsync({ name: trimmed, scopes }).then(
      (res) => {
        if (!res.token) {
          toast.error(failedMessage);
          return;
        }
        setCreatedSecret(res.token);
        setCopyStatus("idle");
        setTokenName("");
        setScopes([]);
      },
      (err) => {
        toast.error(err instanceof Error ? err.message : failedMessage);
      },
    );
  };

  const handleRevoke = (tokenId: string) => {
    const okMessage = t(($) => $.service_tokens.toast_revoked);
    const failMessage = t(($) => $.service_tokens.toast_revoke_failed);
    void revokeToken.mutateAsync(tokenId).then(
      () => {
        setRevokeTokenId(null);
        toast.success(okMessage);
      },
      (err) => {
        toast.error(err instanceof Error ? err.message : failMessage);
      },
    );
  };

  const handleUnbind = (bindingId: string) => {
    const okMessage = t(($) => $.service_tokens.toast_unbound);
    const failMessage = t(($) => $.service_tokens.toast_unbind_failed);
    void deleteIdentity.mutateAsync(bindingId).then(
      () => {
        setUnbindId(null);
        toast.success(okMessage);
      },
      (err) => {
        toast.error(err instanceof Error ? err.message : failMessage);
      },
    );
  };

  const tokens = tokensQuery.data?.tokens ?? [];
  const identities = identitiesQuery.data?.identities ?? [];

  return (
    <SettingsTab title={t(($) => $.service_tokens.title)} scope="workspace">
      {isAdmin ? (
        <SettingsSection
          title={t(($) => $.service_tokens.tokens_section_title)}
          description={t(($) => $.service_tokens.tokens_section_description)}
        >
          <form className="space-y-3" onSubmit={(event) => {
            event.preventDefault();
            handleCreate();
          }}>
            <Input
              value={tokenName}
              onChange={(e) => setTokenName(e.target.value)}
              placeholder={t(($) => $.service_tokens.name_placeholder)}
              aria-label={t(($) => $.service_tokens.name_label)}
              disabled={createToken.isPending}
            />
            <fieldset className="grid gap-2 sm:grid-cols-2">
              <legend className="mb-2 text-body font-medium">
                {t(($) => $.service_tokens.scopes_label)}
              </legend>
              {Object.entries(scopeLabels).map(([scope, label]) => (
                <label key={scope} className="flex items-start gap-2">
                  <Checkbox
                    className="mt-0.5"
                    disabled={createToken.isPending}
                    checked={scopes.includes(scope)}
                    onCheckedChange={(checked) => setScopes((current) =>
                      checked ? [...current, scope] : current.filter((value) => value !== scope),
                    )}
                  />
                  <span className="flex min-w-0 flex-col text-body">
                    {label}
                    <code className="text-caption text-muted-foreground">{scope}</code>
                  </span>
                </label>
              ))}
            </fieldset>
            <Button
              type="submit"
              size="sm"
              disabled={!tokenName.trim() || scopes.length === 0 || createToken.isPending}
              aria-busy={createToken.isPending}
            >
              {createToken.isPending
                ? t(($) => $.service_tokens.creating)
                : t(($) => $.service_tokens.create)}
            </Button>
          </form>

          <SettingsCard>
            {tokensQuery.isLoading && !tokensQuery.data ? (
              <SettingsRow label={t(($) => $.service_tokens.loading)}>{null}</SettingsRow>
            ) : tokens.length === 0 ? (
              <SettingsRow label={t(($) => $.service_tokens.empty)}>{null}</SettingsRow>
            ) : (
              tokens.map((token) => (
                <SettingsRow
                  key={token.id}
                  label={
                    <span className="flex items-center gap-2">
                      <span>{token.name}</span>
                      <Badge variant={token.revoked_at ? "secondary" : "outline"}>
                        {token.revoked_at
                          ? t(($) => $.service_tokens.status_revoked)
                          : t(($) => $.service_tokens.status_active)}
                      </Badge>
                    </span>
                  }
                  description={`${token.token_prefix}… · ${token.scopes.join(", ")}`}
                >
                  {!token.revoked_at ? (
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => setRevokeTokenId(token.id)}
                    >
                      <Trash2 className="mr-1.5 h-3.5 w-3.5" />
                      {t(($) => $.service_tokens.revoke)}
                    </Button>
                  ) : null}
                </SettingsRow>
              ))
            )}
          </SettingsCard>
        </SettingsSection>
      ) : null}

      <SettingsSection
        title={t(($) => $.service_tokens.identities_section_title)}
        description={t(($) => $.service_tokens.identities_section_description)}
      >
        <SettingsCard>
          {identitiesQuery.isLoading && !identitiesQuery.data ? (
            <SettingsRow label={t(($) => $.service_tokens.loading)}>{null}</SettingsRow>
          ) : identities.length === 0 ? (
            <SettingsRow label={t(($) => $.service_tokens.identities_empty)}>{null}</SettingsRow>
          ) : (
            identities.map((identity) => (
              <SettingsRow
                key={identity.id}
                label={
                  <span className="flex items-center gap-2">
                    <Badge variant="outline" className="font-mono">
                      {identity.provider}
                    </Badge>
                    <span className="font-mono text-caption">{identity.external_id}</span>
                  </span>
                }
              >
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => setUnbindId(identity.id)}
                >
                  <Trash2 className="mr-1.5 h-3.5 w-3.5" />
                  {t(($) => $.service_tokens.unbind)}
                </Button>
              </SettingsRow>
            ))
          )}
        </SettingsCard>
      </SettingsSection>

      <Dialog open={Boolean(createdSecret)} onOpenChange={(open) => !open && setCreatedSecret(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.service_tokens.created_title)}</DialogTitle>
            <DialogDescription>{t(($) => $.service_tokens.created_warning)}</DialogDescription>
          </DialogHeader>
          <div className="flex items-center gap-2 rounded-md border bg-muted/40 p-2 font-mono text-caption">
            <code className="min-w-0 flex-1 break-all select-all">{createdSecret}</code>
            <Button
              size="icon-sm"
              variant="outline"
              aria-label={copyStatus === "copied"
                ? t(($) => $.service_tokens.copied)
                : t(($) => $.tokens.created_dialog.copy_tooltip)}
              onClick={async () => {
                if (!createdSecret) return;
                setCopyStatus(await copyText(createdSecret) ? "copied" : "failed");
              }}
            >
              {copyStatus === "copied" ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
            </Button>
          </div>
          {copyStatus === "failed" && (
            <p className="text-caption text-destructive" role="alert">
              {t(($) => $.service_tokens.copy_failed)}
            </p>
          )}
          <DialogFooter>
            <Button size="sm" onClick={() => setCreatedSecret(null)}>
              {t(($) => $.service_tokens.done)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <AlertDialog open={Boolean(revokeTokenId)} onOpenChange={(open) => !open && setRevokeTokenId(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.service_tokens.revoke_title)}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.service_tokens.revoke_description)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t(($) => $.service_tokens.cancel)}</AlertDialogCancel>
            <AlertDialogAction
              disabled={revokeToken.isPending}
              aria-busy={revokeToken.isPending}
              onClick={() => revokeTokenId && handleRevoke(revokeTokenId)}
            >
              {t(($) => $.service_tokens.revoke)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <AlertDialog open={Boolean(unbindId)} onOpenChange={(open) => !open && setUnbindId(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.service_tokens.unbind_title)}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.service_tokens.unbind_description)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t(($) => $.service_tokens.cancel)}</AlertDialogCancel>
            <AlertDialogAction
              disabled={deleteIdentity.isPending}
              aria-busy={deleteIdentity.isPending}
              onClick={() => unbindId && handleUnbind(unbindId)}
            >
              {t(($) => $.service_tokens.unbind)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsTab>
  );
}
