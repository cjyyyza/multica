"use client";

import { useEffect, useState } from "react";
import { Card, CardContent } from "@multica/ui/components/ui/card";
import { Button } from "@multica/ui/components/ui/button";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import type { PreviewExternalIdentityBindTokenResponse } from "@multica/core/types";
import { useNavigation } from "../navigation";
import { useT } from "../i18n";

type BindState =
  | { kind: "loading" }
  | { kind: "needs-auth" }
  | { kind: "preview"; preview: PreviewExternalIdentityBindTokenResponse }
  | { kind: "confirming"; preview: PreviewExternalIdentityBindTokenResponse }
  | { kind: "done"; workspaceName: string; provider: string; externalId: string }
  | { kind: "error"; reason: string };

export function ExternalIdentityBindPage({ token }: { token: string | null }) {
  const { t } = useT("common");
  const user = useAuthStore((s) => s.user);
  const isAuthLoading = useAuthStore((s) => s.isLoading);
  const navigation = useNavigation();
  const [state, setState] = useState<BindState>({ kind: "loading" });

  useEffect(() => {
    if (!token) {
      setState({ kind: "error", reason: "missing_token" });
      return;
    }
    if (isAuthLoading) return;
    if (!user) {
      setState({ kind: "needs-auth" });
      return;
    }
    let cancelled = false;
    setState({ kind: "loading" });
    void api
      .previewExternalIdentityBindToken(token)
      .then((preview) => {
        if (cancelled) return;
        if (!preview.workspace_id || !preview.provider || !preview.external_id) {
          setState({ kind: "error", reason: "unknown" });
          return;
        }
        setState({ kind: "preview", preview });
      })
      .catch((err) => {
        if (cancelled) return;
        setState({ kind: "error", reason: failureReason(err) });
      });
    return () => {
      cancelled = true;
    };
  }, [token, user, isAuthLoading]);

  const handleConfirm = () => {
    if (!token || state.kind !== "preview") return;
    const { preview } = state;
    setState({ kind: "confirming", preview });
    void api
      .redeemExternalIdentityBindToken(token)
      .then((identity) => {
        if (!identity.id || !identity.workspace_id || !identity.external_id) {
          setState({ kind: "error", reason: "unknown" });
          return;
        }
        setState({
          kind: "done",
          workspaceName: preview.workspace_name || preview.workspace_id,
          provider: identity.provider || preview.provider,
          externalId: identity.external_id,
        });
      })
      .catch((err) => {
        setState({ kind: "error", reason: failureReason(err) });
      });
  };

  return (
    <div className="mx-auto flex min-h-screen max-w-md flex-col items-center justify-center p-6">
      <Card className="w-full">
        <CardContent className="space-y-4">
          <h1 className="text-title font-semibold">
            {t(($) => $.external_identity_bind.page_title)}
          </h1>

          {state.kind === "loading" ? (
            <p className="text-body text-muted-foreground">
              {t(($) => $.external_identity_bind.loading)}
            </p>
          ) : state.kind === "needs-auth" ? (
            <>
              <p className="text-body text-muted-foreground">
                {t(($) => $.external_identity_bind.needs_auth)}
              </p>
              <Button
                size="sm"
                onClick={() =>
                  navigation.push(
                    `/login?next=${encodeURIComponent(
                      `/auth/bind?token=${encodeURIComponent(token ?? "")}`,
                    )}`,
                  )
                }
              >
                {t(($) => $.external_identity_bind.sign_in)}
              </Button>
            </>
          ) : state.kind === "preview" || state.kind === "confirming" ? (
            <>
              <dl className="space-y-2 rounded-md border bg-muted/30 p-3 text-caption">
                <div className="flex justify-between gap-3">
                  <dt className="text-muted-foreground">
                    {t(($) => $.external_identity_bind.workspace_label)}
                  </dt>
                  <dd className="font-medium text-right">
                    {state.preview.workspace_name || state.preview.workspace_id}
                  </dd>
                </div>
                <div className="flex justify-between gap-3">
                  <dt className="text-muted-foreground">
                    {t(($) => $.external_identity_bind.provider_label)}
                  </dt>
                  <dd className="font-mono text-right">{state.preview.provider}</dd>
                </div>
                <div className="flex justify-between gap-3">
                  <dt className="text-muted-foreground">
                    {t(($) => $.external_identity_bind.external_id_label)}
                  </dt>
                  <dd className="font-mono text-right break-all">{state.preview.external_id}</dd>
                </div>
                {user?.email ? (
                  <div className="flex justify-between gap-3">
                    <dt className="text-muted-foreground">
                      {t(($) => $.external_identity_bind.multica_account_label)}
                    </dt>
                    <dd className="text-right break-all">{user.email}</dd>
                  </div>
                ) : null}
              </dl>
              <Button
                size="sm"
                disabled={state.kind === "confirming"}
                onClick={handleConfirm}
              >
                {state.kind === "confirming"
                  ? t(($) => $.external_identity_bind.confirming)
                  : t(($) => $.external_identity_bind.confirm)}
              </Button>
            </>
          ) : state.kind === "done" ? (
            <>
              <p className="text-body font-medium">
                {t(($) => $.external_identity_bind.done_title)}
              </p>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.external_identity_bind.done_description, {
                  workspace: state.workspaceName,
                  provider: state.provider,
                  externalId: state.externalId,
                })}
              </p>
            </>
          ) : (
            <>
              <p className="text-body font-medium">
                {t(($) => $.external_identity_bind.error_title)}
              </p>
              <p className="text-caption text-muted-foreground">
                {(() => {
                  switch (state.reason) {
                    case "missing_token":
                      return t(($) => $.external_identity_bind.error_missing_token);
                    case "expired":
                      return t(($) => $.external_identity_bind.error_expired);
                    case "conflict":
                      return t(($) => $.external_identity_bind.error_conflict);
                    case "not_member":
                      return t(($) => $.external_identity_bind.error_not_member);
                    default:
                      return t(($) => $.external_identity_bind.error_unknown);
                  }
                })()}
              </p>
            </>
          )}
        </CardContent>
      </Card>
    </div>
  );
}

function failureReason(err: unknown): string {
  const msg = err instanceof Error ? err.message.toLowerCase() : "";
  if (msg.includes("410") || msg.includes("expired") || msg.includes("already been used") || msg.includes("revoked") || msg.includes("invalid") || msg.includes("not found")) {
    return "expired";
  }
  if (msg.includes("409") || msg.includes("already bound") || msg.includes("conflict")) {
    return "conflict";
  }
  if (msg.includes("403") || msg.includes("member")) {
    return "not_member";
  }
  return "unknown";
}
