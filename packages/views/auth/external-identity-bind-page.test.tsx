import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";
import { ExternalIdentityBindPage } from "./external-identity-bind-page";

const authState = vi.hoisted(() => ({
  user: { id: "user-1", email: "alice@multica.test", name: "Alice" } as
    | { id: string; email: string; name: string }
    | null,
  isLoading: false,
}));

const mocks = vi.hoisted(() => ({
  push: vi.fn(),
  previewExternalIdentityBindToken: vi.fn(),
  redeemExternalIdentityBindToken: vi.fn(),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector: (s: typeof authState) => unknown) => selector(authState),
    { getState: () => authState },
  ),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    previewExternalIdentityBindToken: mocks.previewExternalIdentityBindToken,
    redeemExternalIdentityBindToken: mocks.redeemExternalIdentityBindToken,
  },
}));

vi.mock("../navigation", () => ({
  useNavigation: () => ({ push: mocks.push }),
}));

describe("ExternalIdentityBindPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    authState.user = { id: "user-1", email: "alice@multica.test", name: "Alice" };
    authState.isLoading = false;
  });

  it("previews binding details and redeems only after clicking confirm", async () => {
    mocks.previewExternalIdentityBindToken.mockResolvedValue({
      workspace_id: "ws-1",
      workspace_name: "Acme",
      provider: "popo",
      external_id: "alice@corp.test",
      expires_at: "2026-11-23T12:00:00Z",
    });
    mocks.redeemExternalIdentityBindToken.mockResolvedValue({
      id: "bind-1",
      workspace_id: "ws-1",
      user_id: "user-1",
      provider: "popo",
      external_id: "alice@corp.test",
      bound_at: "2026-11-23T11:50:00Z",
      updated_at: "2026-11-23T11:50:00Z",
    });

    renderWithI18n(<ExternalIdentityBindPage token="exbind_abc" />);

    expect(await screen.findByText("Acme")).toBeTruthy();
    expect(screen.getByText("popo")).toBeTruthy();
    expect(screen.getByText("alice@corp.test")).toBeTruthy();
    expect(mocks.redeemExternalIdentityBindToken).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: /Confirm link/i }));

    await waitFor(() => {
      expect(mocks.redeemExternalIdentityBindToken).toHaveBeenCalledWith("exbind_abc");
    });
    expect(await screen.findByText(/Account linked/i)).toBeTruthy();
  });

  it("prompts sign-in with return URL when unauthenticated", async () => {
    authState.user = null;
    renderWithI18n(<ExternalIdentityBindPage token="exbind_xyz" />);

    const btn = await screen.findByRole("button", { name: /Sign in/i });
    fireEvent.click(btn);
    expect(mocks.push).toHaveBeenCalledWith(
      "/login?next=%2Fauth%2Fbind%3Ftoken%3Dexbind_xyz",
    );
  });
});
