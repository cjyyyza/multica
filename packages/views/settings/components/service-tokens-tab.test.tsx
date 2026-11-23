import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { ServiceTokensTab } from "./service-tokens-tab";

const roleRef = vi.hoisted(() => ({ current: "owner" as "owner" | "admin" | "member" }));
const mocks = vi.hoisted(() => ({
  listWorkspaceServiceTokens: vi.fn(),
  createWorkspaceServiceToken: vi.fn(),
  revokeWorkspaceServiceToken: vi.fn(),
  listMyExternalIdentities: vi.fn(),
  deleteMyExternalIdentity: vi.fn(),
  copyText: vi.fn(),
}));

vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: mocks.copyText }));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: roleRef.current }),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listWorkspaceServiceTokens: mocks.listWorkspaceServiceTokens,
    createWorkspaceServiceToken: mocks.createWorkspaceServiceToken,
    revokeWorkspaceServiceToken: mocks.revokeWorkspaceServiceToken,
    listMyExternalIdentities: mocks.listMyExternalIdentities,
    deleteMyExternalIdentity: mocks.deleteMyExternalIdentity,
  },
}));

function renderTab() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <ServiceTokensTab />
    </QueryClientProvider>,
  );
}

describe("ServiceTokensTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    roleRef.current = "owner";
    mocks.listWorkspaceServiceTokens.mockResolvedValue({ tokens: [] });
    mocks.listMyExternalIdentities.mockResolvedValue({
      identities: [
        {
          id: "id-1",
          workspace_id: "ws-1",
          user_id: "u-1",
          provider: "popo",
          external_id: "alice@corp.test",
          bound_at: "2026-11-23T00:00:00Z",
          updated_at: "2026-11-23T00:00:00Z",
        },
      ],
    });
  });

  it("issues only the selected permissions and keeps the one-time token available after a copy failure", async () => {
    mocks.createWorkspaceServiceToken.mockResolvedValue({
      token: "mst_secret_123",
      service_token: {
        id: "tok-1",
        workspace_id: "ws-1",
        name: "POPO Partner A",
        scopes: ["events:read"],
        token_prefix: "mst_secret_1",
        created_by: "u-1",
        created_at: "2026-11-23T00:00:00Z",
        last_used_at: null,
        revoked_at: null,
      },
    });

    renderTab();

    expect(await screen.findByText("alice@corp.test")).toBeTruthy();

    const input = await screen.findByLabelText(/Token name/i);
    fireEvent.change(input, { target: { value: "POPO Partner A" } });
    const create = screen.getByRole("button", { name: /Create token/i });
    expect(create).toBeDisabled();
    expect(screen.getAllByRole("checkbox", { checked: false })).toHaveLength(6);
    const events = screen.getByRole("checkbox", { name: /events:read/ });
    fireEvent.click(events);
    expect(create).toBeEnabled();
    fireEvent.click(events);
    expect(create).toBeDisabled();
    fireEvent.click(events);
    fireEvent.click(create);

    await waitFor(() => {
      expect(mocks.createWorkspaceServiceToken).toHaveBeenCalledWith("ws-1", {
        name: "POPO Partner A",
        scopes: ["events:read"],
      });
    });
    expect(await screen.findByText("mst_secret_123")).toBeTruthy();
    const copy = screen.getByRole("button", { name: /copy token/i });
    mocks.copyText.mockResolvedValueOnce(false).mockResolvedValueOnce(true);
    fireEvent.click(copy);
    expect(await screen.findByRole("alert")).toHaveTextContent(/copy it manually/i);
    expect(screen.getByText("mst_secret_123")).toBeVisible();
    fireEvent.click(copy);
    expect(await screen.findByRole("button", { name: /copied/i })).toBeVisible();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(mocks.copyText).toHaveBeenCalledWith("mst_secret_123");
  });

  it("hides service token management for regular members while showing their external identities", async () => {
    roleRef.current = "member";
    renderTab();

    expect(await screen.findByText("alice@corp.test")).toBeTruthy();
    expect(screen.queryByLabelText(/Token name/i)).toBeNull();
    expect(mocks.listWorkspaceServiceTokens).not.toHaveBeenCalled();
  });
});
