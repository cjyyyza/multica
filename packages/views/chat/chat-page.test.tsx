// @vitest-environment jsdom

import { StrictMode, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useAppearanceStore } from "@multica/core/appearance";
import type { Agent, ChatSession } from "@multica/core/types";
import { ApiError } from "@multica/core/api";
import { configStore } from "@multica/core/config";
import {
  RequirementDetailSchema,
  type RequirementDetail,
  type RequirementOpenResponse,
} from "@multica/core/requirements";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../locales/en/common.json";
import enChat from "../locales/en/chat.json";
import {
  NavigationProvider,
  type NavigationAdapter,
} from "../navigation";

const TEST_RESOURCES = { en: { common: enCommon, chat: enChat } };

const lastMessageListProps = vi.hoisted(() => ({
  current: null as null | { revealKey?: string | null; enterTransition?: string | null },
}));
const mockArchiveOutcome = vi.hoisted(() => ({
  current: { moved: false } as
    | { moved: false }
    | { moved: true; targetSessionId: string; direction: "next" | "prev" }
    | { moved: true; targetSessionId: null; direction: null },
}));
const mockHasMessages = vi.hoisted(() => ({ current: false }));
const mockAdvanceSelectionAfterArchive = vi.hoisted(() =>
  vi.fn(() => {
    const outcome = mockArchiveOutcome.current;
    if (outcome.moved) mockSetActiveSession(outcome.targetSessionId);
    return outcome;
  }),
);
const mockArchiveSession = vi.hoisted(() => vi.fn());
const mockSelectSession = vi.hoisted(() =>
  vi.fn((session: { id: string }) => mockSetActiveSession(session.id)),
);

// These tests target the page-level URL wiring (`?agent=` / `?session=`), so
// the conversation internals are stubbed and the controller is replaced with
// a ref-driven fake the tests can steer. The thread-list stub stays
// interactive: selecting a thread is the user action that must supersede a
// pending `?agent=` intent.
vi.mock("./components/chat-message-list", () => ({
  ChatMessageList: ({
    quickActionsDisabled,
    revealKey,
    enterTransition,
  }: {
    quickActionsDisabled?: boolean;
    revealKey?: string | null;
    enterTransition?: string | null;
  }) => {
    lastMessageListProps.current = { revealKey, enterTransition };
    return (
      <div
        data-testid="chat-message-list"
        data-quick-actions-disabled={quickActionsDisabled ? "true" : "false"}
        data-reveal-key={revealKey ?? ""}
        data-enter-transition={enterTransition ?? ""}
      >
        chat-message-list
      </div>
    );
  },
  ChatMessageSkeleton: () => <div>chat-message-skeleton</div>,
}));
vi.mock("./components/chat-input", () => ({
  ChatInput: ({ disabled, projectLocked, requirementClarifying }: { disabled?: boolean; projectLocked?: boolean; requirementClarifying?: boolean }) => (
    <div
      data-disabled={disabled ? "true" : "false"}
      data-project-locked={projectLocked ? "true" : "false"}
      data-requirement-clarifying={requirementClarifying ? "true" : "false"}
    >
      chat-input
    </div>
  ),
}));
vi.mock("./components/chat-thread-list", () => ({
  ChatThreadList: ({
    activeSessionId,
    onSelectSession,
    onArchive,
  }: {
    activeSessionId: string | null;
    onSelectSession: (s: { id: string; agent_id: string }) => void;
    onArchive: (s: { id: string; agent_id: string }) => void;
  }) => (
    <div>
      <button
        type="button"
        onClick={() => onSelectSession({ id: "session-9", agent_id: "agent-9" })}
      >
        select-thread
      </button>
      <button
        type="button"
        onClick={() =>
          onArchive({ id: activeSessionId ?? "session-1", agent_id: "agent-1" })
        }
      >
        archive-active-thread
      </button>
    </div>
  ),
}));
const mockCurrentSession = vi.hoisted(() => ({
  current: null as { id: string; agent_id: string } | null,
}));

vi.mock("./components/chat-session-header", () => ({
  ChatSessionHeader: ({
    session,
    onArchive,
  }: {
    session: { id: string; agent_id: string };
    onArchive?: (s: { id: string; agent_id: string }) => void;
  }) => (
    <div>
      <span>chat-session-header</span>
      {onArchive && (
        <button type="button" onClick={() => onArchive(session)}>
          archive-from-header
        </button>
      )}
    </div>
  ),
}));
vi.mock("./components/chat-wakeups", () => ({
  ChatWakeupStrip: () => null,
  useChatWakeups: () => [],
}));
vi.mock("./components/chat-empty-state", () => ({
  EmptyState: () => <div>chat-empty-state</div>,
}));
vi.mock("./components/new-chat-button", () => ({
  NewChatButton: () => <div>new-chat-button</div>,
}));
vi.mock("./components/offline-banner", () => ({
  OfflineBanner: () => null,
}));
vi.mock("./components/no-agent-banner", () => ({
  NoAgentBanner: () => null,
}));
vi.mock("../common/app-requests", () => ({
  ChatAppRequests: () => null,
}));
vi.mock("../common/app-requests", () => ({
  ChatAppRequests: () => null,
}));
vi.mock("./components/archived-agent-banner", () => ({
  ArchivedAgentBanner: () => null,
}));
// Same width-driven layout mock the inbox page tests use: the deep-link tests
// all want the desktop two-pane layout, the breakpoint tests at the bottom set
// their own width.
// iPhone Duo's inner screen: 669px wide held upright, 951px held sideways.
const FOLD_INNER_PORTRAIT = 669;
const FOLD_INNER_LANDSCAPE = 951;
const TABLET = 768;
const DESKTOP = 1440;
const layout = vi.hoisted(() => ({ width: 1440 }));
vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => layout.width < 768,
  useIsCompact: () => layout.width < 768,
}));
vi.mock("@multica/core/paths", () => ({
  useRequiredWorkspaceSlug: () => "acme",
  useWorkspacePaths: () => ({
    chat: () => "/acme/chat",
    chatSession: (id: string) => `/acme/chat?session=${id}`,
  }),
}));
const platformWorkspace = vi.hoisted(() => ({ slug: "acme" }));
vi.mock("@multica/core/platform", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/platform")>()),
  getCurrentSlug: () => platformWorkspace.slug,
}));

const requirementSurfaceRef = vi.hoisted(() => ({
  current: {
    detail: null as import("@multica/core/requirements").RequirementDetail | null,
    error: null as Error | null,
    isLoading: false,
    canCompose: true,
    projectLocked: false,
  },
}));
const requirementSurfaceArgsRef = vi.hoisted(() => ({
  current: null as null | {
    wsId?: string;
    requirementId?: string | null;
    chatSessionId?: string | null;
    chatSession?: ChatSession | null;
  },
}));
// Fake controller session-list state: ChatPage forwards the loaded row as the
// Requirement surface's `chatSession` hint, so the hook can follow its additive
// `requirement_id` without any participant probe.
const controllerSessionRef = vi.hoisted(() => ({
  current: {
    currentSession: null as ChatSession | null,
  },
}));
const openRequirementMutationRef = vi.hoisted(() => ({
  current: {
    mutateAsync: vi.fn(),
    error: null as Error | null,
    isPending: false,
  },
}));
const hasMessagesRef = vi.hoisted(() => ({ current: false }));
vi.mock("@multica/core/requirements", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/requirements")>()),
  useOpenRequirement: () => openRequirementMutationRef.current,
}));
vi.mock("../requirements", async () => {
  const openIntentActual = await vi.importActual<
    typeof import("../requirements/use-requirement-open-intent")
  >("../requirements/use-requirement-open-intent");
  const surfaceActual = await vi.importActual<
    typeof import("../requirements/use-requirement-surface")
  >("../requirements/use-requirement-surface");
  return {
    RequirementFlowPanel: () => <div>requirement-flow-panel</div>,
    RequirementIntakeDialog: ({ children }: { children?: ReactNode }) => <>{children}</>,
    RequirementIntakeTrigger: () => <button type="button">New requirement</button>,
    // Record what ChatPage forwards; the surface itself is steered through
    // requirementSurfaceRef.
    useRequirementSurface: (
      args: Parameters<typeof surfaceActual.useRequirementSurface>[0],
    ) => {
      requirementSurfaceArgsRef.current = args;
      return requirementSurfaceRef.current;
    },
    useRequirementOpenIntent: openIntentActual.useRequirementOpenIntent,
  };
});

// The store mock is REACTIVE like real Zustand: setActiveSession replaces the
// snapshot and notifies subscribers, and the controller mock subscribes via
// useSyncExternalStore. A plain mutable ref would let React bail out of
// committing the post-effect re-render (no React state changed), leaving the
// DOM frozen on the first commit — which silently hides exactly the class of
// bug the StrictMode regression below exists to catch.
const storeRef = vi.hoisted(() => ({
  current: { activeSessionId: null as string | null },
}));
const storeListeners = vi.hoisted(() => new Set<() => void>());
const availableAgentsRef = vi.hoisted(() => ({ current: [] as Agent[] }));
const agentsSettledRef = vi.hoisted(() => ({ current: true }));
const mockStartNewChat = vi.hoisted(() => vi.fn());
const mockToastError = vi.hoisted(() => vi.fn());
const mockSetActiveSession = vi.hoisted(() =>
  vi.fn((id: string | null) => {
    storeRef.current = { ...storeRef.current, activeSessionId: id };
    storeListeners.forEach((l) => l());
  }),
);
const subscribeToStore = vi.hoisted(() => (cb: () => void) => {
  storeListeners.add(cb);
  return () => storeListeners.delete(cb);
});

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: mockToastError },
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: Object.assign(
    (selector?: (s: { activeSessionId: string | null }) => unknown) =>
      selector ? selector(storeRef.current) : storeRef.current,
    { getState: () => storeRef.current },
  ),
}));

vi.mock("./components/use-chat-controller", async () => {
  const { useSyncExternalStore } = await import("react");
  return {
    useChatController: () => ({
      wsId: "ws-1",
      user: { id: "user-1" },
      agents: availableAgentsRef.current,
      availableAgents: availableAgentsRef.current,
      agentsSettled: agentsSettledRef.current,
      sessions: [],
      activeSessionId: useSyncExternalStore(
        subscribeToStore,
        () => storeRef.current,
      ).activeSessionId,
      selectedAgentId: null,
      currentSession: mockCurrentSession.current ?? controllerSessionRef.current.currentSession,
      isSessionArchived: false,
      isAgentArchived: false,
      isAgentRuntimeBound: true,
      activeAgent: availableAgentsRef.current[0] ?? null,
      noAgent: false,
      availability: "online",
      messages: [],
      pendingTask: null,
      pendingTaskId: null,
      showSkeleton: false,
      hasMessages: mockHasMessages.current || hasMessagesRef.current,
      firstItemIndex: 0,
      hasOlderMessages: false,
      isFetchingOlderMessages: false,
      fetchOlderMessages: vi.fn(),
      restoreDraftRequest: null,
      handleRestoreDraftConsumed: vi.fn(),
      focusInputRequest: 0,
      handleSend: vi.fn(),
      handleStop: vi.fn(),
      handleUploadFile: vi.fn(),
      handleNewChat: vi.fn(),
      handleStartNewChat: mockStartNewChat,
      handleSelectSession: mockSelectSession,
      advanceSelectionAfterArchive: mockAdvanceSelectionAfterArchive,
      archiveSession: mockArchiveSession,
      setActiveSession: mockSetActiveSession,
      setSelectedAgentId: vi.fn(),
    }),
  };
});

import { ChatPage } from "./chat-page";

const agent: Agent = {
  id: "agent-1",
  workspace_id: "ws-1",
  runtime_id: "runtime-1",
  name: "Lambda",
  description: "",
  instructions: "",
  avatar_url: null,
  runtime_mode: "local",
  runtime_config: {},
  custom_args: [],
  visibility: "workspace",
  permission_mode: "public_to",
  invocation_targets: [{ target_type: "workspace", target_id: null }],
  status: "idle",
  max_concurrent_tasks: 1,
  model: "",
  owner_id: "user-2",
  skills: [],
  created_at: "2026-05-28T00:00:00Z",
  updated_at: "2026-05-28T00:00:00Z",
  archived_at: null,
  archived_by: null,
};

const NO_ACCESS_MSG = "You don't have access to chat with this agent.";

function makeChatSession(overrides: Partial<ChatSession> = {}): ChatSession {
  return {
    id: "chat-1",
    workspace_id: "ws-1",
    agent_id: "agent-1",
    creator_id: "user-1",
    title: "Chat",
    status: "active",
    has_unread: false,
    requirement_id: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function renderPage(search: string, { strict = false } = {}) {
  const replace = vi.fn();
  let navigation: NavigationAdapter = {
    push: vi.fn(),
    replace,
    back: vi.fn(),
    pathname: "/acme/chat",
    searchParams: new URLSearchParams(search),
    hash: "",
    getShareableUrl: (path) => path,
  };
  // A fresh element per render — reusing one element object lets React bail
  // out of re-rendering, which would make the rerender-based tests vacuous.
  // ChatPage reads the client-only quick-actions pending marker via useQuery,
  // so the page needs a QueryClient like it has in the real app shell.
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const makeUi = () => {
    const page = (
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <NavigationProvider value={navigation}>
            <ChatPage />
          </NavigationProvider>
        </I18nProvider>
      </QueryClientProvider>
    );
    return strict ? <StrictMode>{page}</StrictMode> : page;
  };
  const view = render(makeUi());
  return {
    replace,
    rerender: (
      { pathname, search }: { pathname?: string; search?: string } = {},
    ) => {
      navigation = {
        ...navigation,
        pathname: pathname ?? navigation.pathname,
        searchParams:
          search === undefined ? navigation.searchParams : new URLSearchParams(search),
      };
      view.rerender(makeUi());
    },
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  configStore.getState().setFeatureFlags({});
  storeRef.current = { activeSessionId: null };
  storeListeners.clear();
  availableAgentsRef.current = [agent];
  agentsSettledRef.current = true;
  platformWorkspace.slug = "acme";
  layout.width = DESKTOP;
  requirementSurfaceRef.current = {
    detail: null,
    error: null,
    isLoading: false,
    canCompose: true,
    projectLocked: false,
  };
  requirementSurfaceArgsRef.current = null;
  controllerSessionRef.current = {
    currentSession: null,
  };
  openRequirementMutationRef.current = {
    mutateAsync: vi.fn(),
    error: null as Error | null,
    isPending: false,
  };
  hasMessagesRef.current = false;
  lastMessageListProps.current = null;
  mockArchiveOutcome.current = { moved: false };
  mockHasMessages.current = false;
  mockCurrentSession.current = null;
});

describe("ChatPage Requirement intake entry", () => {
  it.each([FOLD_INNER_PORTRAIT, DESKTOP])("offers first-time intake at width %s when enabled", (width) => {
    layout.width = width;
    configStore.getState().setFeatureFlags({ requirement_flow: true });
    renderPage("");

    expect(screen.getByRole("button", { name: "New requirement" })).toBeInTheDocument();
    expect(screen.queryByTestId("requirement-flow-panel")).not.toBeInTheDocument();
  });

  it("hides intake while Requirement flow is disabled", () => {
    renderPage("");
    expect(screen.queryByRole("button", { name: "New requirement" })).not.toBeInTheDocument();
  });
});

describe("ChatPage URL synchronization", () => {
  it.each(["/globex/issues", "/acme/issues"])(
    "does not redirect back to chat when the retained page observes %s",
    (pathname) => {
      const { replace, rerender } = renderPage("session=session-1");
      expect(storeRef.current.activeSessionId).toBe("session-1");
      mockSetActiveSession.mockClear();

      // App Router can retain the outgoing page after the shared navigation
      // adapter has already published the destination URL.
      rerender({ pathname, search: "" });

      expect(replace).not.toHaveBeenCalled();
      expect(mockSetActiveSession).not.toHaveBeenCalled();
    },
  );

  it.each([null, "session-3"])(
    "does not write the rehydrated session %s into the outgoing workspace's URL",
    (sessionId) => {
      const { replace, rerender } = renderPage("session=session-1");
      rerender({ pathname: "/globex/issues" });
      mockSetActiveSession.mockClear();
      replace.mockClear();

      act(() => {
        mockSetActiveSession(sessionId);
      });

      expect(storeRef.current.activeSessionId).toBe(sessionId);
      expect(mockSetActiveSession).toHaveBeenCalledTimes(1);
      expect(replace).not.toHaveBeenCalled();
    },
  );

  it.each([null, "session-3"])(
    "ignores rehydration to %s before the destination pathname commits",
    (sessionId) => {
      const { replace } = renderPage("session=session-1");
      mockSetActiveSession.mockClear();

      // The incoming layout can rehydrate the shared store while the
      // outgoing page's navigation adapter still reports /acme/chat.
      platformWorkspace.slug = "globex";
      act(() => {
        mockSetActiveSession(sessionId);
      });

      expect(storeRef.current.activeSessionId).toBe(sessionId);
      expect(mockSetActiveSession).toHaveBeenCalledTimes(1);
      expect(replace).not.toHaveBeenCalled();
    },
  );

  it("resumes synchronization when returning to the same chat URL", () => {
    const { replace, rerender } = renderPage("session=session-1");
    rerender({ pathname: "/globex/issues", search: "session=session-1" });
    act(() => {
      mockSetActiveSession("session-2");
    });
    replace.mockClear();
    mockSetActiveSession.mockClear();

    rerender({ pathname: "/acme/chat" });

    expect(mockSetActiveSession).toHaveBeenCalledWith("session-1");
    expect(storeRef.current.activeSessionId).toBe("session-1");
    expect(replace).not.toHaveBeenCalled();
  });

  it("mirrors thread selection and clearing while the chat route is current", () => {
    const { replace } = renderPage("session=session-1");

    act(() => {
      mockSetActiveSession("session-2");
    });
    expect(replace).toHaveBeenLastCalledWith("/acme/chat?session=session-2");

    act(() => {
      mockSetActiveSession(null);
    });
    expect(replace).toHaveBeenLastCalledWith("/acme/chat");
  });

  it.each(["pathname", "rehydration"])(
    "does not consume a pending agent link after workspace switching starts via %s",
    (transition) => {
      availableAgentsRef.current = [];
      agentsSettledRef.current = false;
      const { replace, rerender } = renderPage("agent=agent-1");

      availableAgentsRef.current = [agent];
      agentsSettledRef.current = true;
      if (transition === "rehydration") platformWorkspace.slug = "globex";
      rerender({
        pathname: transition === "pathname" ? "/globex/chat" : "/acme/chat",
      });

      expect(mockStartNewChat).not.toHaveBeenCalled();
      expect(mockToastError).not.toHaveBeenCalled();
      expect(replace).not.toHaveBeenCalled();
    },
  );
});

describe("ChatPage ?agent= deep link", () => {
  it("starts a new chat with the linked agent and strips the param", () => {
    const { replace } = renderPage("agent=agent-1");
    expect(mockStartNewChat).toHaveBeenCalledTimes(1);
    expect(mockStartNewChat).toHaveBeenCalledWith(agent);
    expect(replace).toHaveBeenCalledWith("/acme/chat");
    // composingNew opened the conversation pane instead of the neutral prompt.
    expect(screen.getByText("chat-input")).toBeInTheDocument();
  });

  it("consumes the intent only once even while the param is still in the URL", () => {
    // navigation.replace is async in real adapters — the param outlives the
    // consuming render. The real controller also allocates a fresh
    // availableAgents array every render (it filters), so the effect re-runs;
    // only the consumed-intent guard stops a second chat from starting.
    const { rerender } = renderPage("agent=agent-1");
    availableAgentsRef.current = [agent];
    rerender();
    expect(mockStartNewChat).toHaveBeenCalledTimes(1);
  });

  it("stays pending without a toast while the agent/member queries load", () => {
    availableAgentsRef.current = [];
    agentsSettledRef.current = false;
    const { replace } = renderPage("agent=agent-1");
    expect(mockStartNewChat).not.toHaveBeenCalled();
    expect(mockToastError).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
  });

  it("waits for the agent list to resolve before consuming the intent", () => {
    availableAgentsRef.current = [];
    agentsSettledRef.current = false;
    const { replace, rerender } = renderPage("agent=agent-1");
    expect(mockStartNewChat).not.toHaveBeenCalled();
    availableAgentsRef.current = [agent];
    agentsSettledRef.current = true;
    rerender();
    expect(mockStartNewChat).toHaveBeenCalledWith(agent);
    expect(replace).toHaveBeenCalledWith("/acme/chat");
  });

  it("toasts and strips the param once the list settles without the agent", () => {
    // Revoked access, archived agent, or a bad id: a settled miss must
    // explain itself and consume the intent so a later refetch that surfaces
    // the agent cannot auto-start a chat without a fresh click.
    const { replace, rerender } = renderPage("agent=other-agent");
    expect(mockStartNewChat).not.toHaveBeenCalled();
    expect(mockToastError).toHaveBeenCalledWith(NO_ACCESS_MSG);
    expect(replace).toHaveBeenCalledWith("/acme/chat");
    expect(screen.queryByText("chat-input")).not.toBeInTheDocument();
    rerender();
    expect(mockToastError).toHaveBeenCalledTimes(1);
  });

  it("lets an explicit thread selection supersede a still-pending intent", () => {
    // Deferred-intent race (review P1): the user picks a thread while the
    // agent/member queries are still loading; when they settle, the stale
    // deep link must NOT fire and clobber that selection.
    availableAgentsRef.current = [];
    agentsSettledRef.current = false;
    const { replace, rerender } = renderPage("agent=agent-1");
    fireEvent.click(screen.getByRole("button", { name: "select-thread" }));
    availableAgentsRef.current = [agent];
    agentsSettledRef.current = true;
    rerender();
    expect(mockStartNewChat).not.toHaveBeenCalled();
    expect(mockToastError).not.toHaveBeenCalled();
    expect(replace).toHaveBeenLastCalledWith("/acme/chat?session=session-9");
  });

  it("opens the compose pane under StrictMode with a persisted previous session", () => {
    // StrictMode replays mount effects with render-captured values (review
    // P2): the composingNew reset must read the LIVE store value, or the
    // stale persisted session re-closes the pane the intent just opened —
    // while the consumed-intent guard rightly refuses to fire again.
    storeRef.current = { activeSessionId: "old-session" };
    const { replace } = renderPage("agent=agent-1", { strict: true });
    expect(mockStartNewChat).toHaveBeenCalledTimes(1);
    expect(replace).toHaveBeenCalledWith("/acme/chat");
    expect(screen.getByText("chat-input")).toBeInTheDocument();
  });
});

describe("ChatPage responsive layout", () => {
  const SELECT_PROMPT = "Pick a conversation, or start a new one with +";

  it("folds to a single column on a foldable's inner screen held upright", () => {
    // Below the compact breakpoint, with nothing open, the page spends the
    // whole width on the thread list instead of an empty conversation pane.
    layout.width = FOLD_INNER_PORTRAIT;
    renderPage("");

    expect(
      screen.getByRole("button", { name: "select-thread" }),
    ).toBeInTheDocument();
    expect(screen.queryByText(SELECT_PROMPT)).not.toBeInTheDocument();
  });

  it("gives the open conversation the whole upright inner screen", () => {
    // Opening a thread replaces the list, so the way back has to travel with
    // the conversation — same trip the phone layout already had.
    layout.width = FOLD_INNER_PORTRAIT;
    // The page reconciles the store against `?session=`, so the open thread has
    // to be in the URL too — otherwise the sync effect closes it.
    storeRef.current = { activeSessionId: "session-1" };
    renderPage("session=session-1");

    expect(
      screen.queryByRole("button", { name: "select-thread" }),
    ).not.toBeInTheDocument();
    expect(screen.getByText("chat-input")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Chat" })).toBeInTheDocument();
  });

  it.each([TABLET, FOLD_INNER_LANDSCAPE])("keeps both panes at %spx", (width) => {
    // 768px is the first width that keeps two panes. The nav auto-collapses
    // there instead (see the sidebar), so the thread list stays on screen next
    // to an open conversation.
    layout.width = width;
    storeRef.current = { activeSessionId: "session-1" };
    renderPage("session=session-1");

    expect(
      screen.getByRole("button", { name: "select-thread" }),
    ).toBeInTheDocument();
    expect(screen.getByText("chat-input")).toBeInTheDocument();
  });
});

describe("ChatPage Requirement flow", () => {
  function makeRequirement(overrides: Partial<RequirementDetail> = {}): RequirementDetail {
    return RequirementDetailSchema.parse({
      id: "req-1",
      workspaceId: "ws-1",
      requesterId: "user-1",
      revision: 4,
      state: "clarifying",
      intakeState: "clarifying",
      permissions: { canOpen: true },
      ...overrides,
    });
  }

  function deferred<T>() {
    let resolve!: (value: T) => void;
    const promise = new Promise<T>((done) => { resolve = done; });
    return { promise, resolve };
  }

  it("waits for detail and opens once under StrictMode before selecting the session", async () => {
    const response = deferred<RequirementOpenResponse>();
    openRequirementMutationRef.current.mutateAsync = vi.fn().mockReturnValue(response.promise);
    requirementSurfaceRef.current = {
      detail: null,
      error: null,
      isLoading: true,
      canCompose: false,
      projectLocked: false,
    };
    const { replace, rerender } = renderPage("requirement=req-1", { strict: true });
    expect(openRequirementMutationRef.current.mutateAsync).not.toHaveBeenCalled();

    requirementSurfaceRef.current = {
      detail: makeRequirement(),
      error: null,
      isLoading: false,
      canCompose: false,
      projectLocked: true,
    };
    rerender();
    await waitFor(() => expect(openRequirementMutationRef.current.mutateAsync).toHaveBeenCalledTimes(1));
    expect(openRequirementMutationRef.current.mutateAsync).toHaveBeenCalledWith({
      expectedRevision: 4,
      idempotencyKey: expect.any(String),
    });
    expect(replace).not.toHaveBeenCalledWith("/acme/chat?session=chat-1");

    response.resolve({
      requirement: makeRequirement({ chatSessionId: "chat-1" }),
      session: { id: "chat-1" } as RequirementOpenResponse["session"],
    });
    await waitFor(() => expect(storeRef.current.activeSessionId).toBe("chat-1"));
    expect(replace).toHaveBeenCalledWith("/acme/chat?session=chat-1&requirement=req-1");
    expect(openRequirementMutationRef.current.mutateAsync).toHaveBeenCalledTimes(1);
  });

  it("lands a cached Requirement deep link when another chat was active", async () => {
    storeRef.current = { activeSessionId: "session-8" };
    requirementSurfaceRef.current = {
      detail: makeRequirement({ chatSessionId: "chat-1" }),
      error: null,
      isLoading: false,
      canCompose: true,
      projectLocked: true,
    };
    const { replace, rerender } = renderPage("requirement=req-1", { strict: true });

    await waitFor(() => expect(storeRef.current.activeSessionId).toBe("chat-1"));
    expect(replace).toHaveBeenCalledWith("/acme/chat?session=chat-1&requirement=req-1");
    expect(openRequirementMutationRef.current.mutateAsync).not.toHaveBeenCalled();
    expect(screen.getByText("chat-input")).toHaveAttribute("data-requirement-clarifying", "true");

    replace.mockClear();
    rerender({ search: "session=chat-1&requirement=req-1" });
    expect(storeRef.current.activeSessionId).toBe("chat-1");
    expect(replace).not.toHaveBeenCalled();
  });

  it("does not let a slow open overwrite an explicit thread selection", async () => {
    const response = deferred<RequirementOpenResponse>();
    openRequirementMutationRef.current.mutateAsync = vi.fn().mockReturnValue(response.promise);
    requirementSurfaceRef.current = {
      detail: makeRequirement(),
      error: null,
      isLoading: false,
      canCompose: false,
      projectLocked: true,
    };
    const { replace } = renderPage("requirement=req-1");
    await waitFor(() => expect(openRequirementMutationRef.current.mutateAsync).toHaveBeenCalledTimes(1));

    fireEvent.click(screen.getByRole("button", { name: "select-thread" }));
    expect(storeRef.current.activeSessionId).toBe("session-9");
    response.resolve({
      requirement: makeRequirement({ chatSessionId: "chat-1" }),
      session: { id: "chat-1" } as RequirementOpenResponse["session"],
    });
    await act(async () => { await Promise.resolve(); });

    expect(storeRef.current.activeSessionId).toBe("session-9");
    expect(replace).toHaveBeenLastCalledWith("/acme/chat?session=session-9");
    expect(replace).not.toHaveBeenCalledWith("/acme/chat?session=chat-1");
  });

  it.each([
    { issueId: "issue-1", state: "done" as const },
    { state: "cancelled" as const, cancelledAt: "2026-01-01T00:00:00Z" },
  ])("closes composer and quick actions for a terminal Requirement", (terminal) => {
    requirementSurfaceRef.current = {
      detail: makeRequirement({ chatSessionId: "chat-1", ...terminal }),
      error: null,
      isLoading: false,
      canCompose: false,
      projectLocked: true,
    };
    hasMessagesRef.current = true;
    renderPage("session=chat-1");

    expect(screen.getByText("chat-input")).toHaveAttribute("data-disabled", "true");
    expect(screen.getByText("chat-input")).toHaveAttribute("data-project-locked", "true");
    expect(screen.getByText("chat-message-list")).toHaveAttribute("data-quick-actions-disabled", "true");
    expect(screen.getByText("requirement-flow-panel")).toBeInTheDocument();
  });

  it.each(["requirement_flow_disabled", "plan_mode_not_supported"])(
    "does not retry or select a session after open returns %s",
    async (code) => {
      const error = new ApiError("open rejected", 403, "Forbidden", { code });
      openRequirementMutationRef.current.mutateAsync = vi.fn().mockRejectedValue(error);
      requirementSurfaceRef.current = {
        detail: makeRequirement(),
        error: null,
        isLoading: false,
        canCompose: false,
        projectLocked: true,
      };
      layout.width = FOLD_INNER_PORTRAIT;
      const { replace, rerender } = renderPage("requirement=req-1");
      await waitFor(() => expect(openRequirementMutationRef.current.mutateAsync).toHaveBeenCalledTimes(1));

      act(() => {
        openRequirementMutationRef.current.error = error;
      });
      rerender();
      expect(await screen.findByText("open rejected")).toBeInTheDocument();
      expect(storeRef.current.activeSessionId).toBeNull();
      expect(replace).not.toHaveBeenCalledWith("/acme/chat?session=chat-1");

      rerender();
      expect(openRequirementMutationRef.current.mutateAsync).toHaveBeenCalledTimes(1);

      fireEvent.click(screen.getByRole("button", { name: "Chat" }));
      expect(replace).toHaveBeenLastCalledWith("/acme/chat");
      rerender({ search: "" });
      expect(screen.getByRole("button", { name: "select-thread" })).toBeInTheDocument();
    },
  );
});

describe("ChatPage requirement chat-session hint", () => {
  it.each(["session=chat-bound", "session=chat-bound&requirement=req-1"])(
    "uses the loaded Requirement binding after opening %s",
    (search) => {
      const row = makeChatSession({ id: "chat-bound", requirement_id: "req-1" });
      controllerSessionRef.current = { currentSession: row };
      storeRef.current = { activeSessionId: row.id };
      renderPage(search);

      expect(requirementSurfaceArgsRef.current?.requirementId).toBeUndefined();
      expect(requirementSurfaceArgsRef.current?.chatSession).toBe(row);
      expect(openRequirementMutationRef.current.mutateAsync).not.toHaveBeenCalled();
    },
  );

  it("passes no loaded row while the session list has not settled", () => {
    // The hint stays null so the hook waits for the projection instead of
    // probing: no participant-probe fallback exists on the normal path.
    controllerSessionRef.current = { currentSession: null };
    storeRef.current = { activeSessionId: "chat-1" };
    renderPage("session=chat-1");

    expect(requirementSurfaceArgsRef.current?.chatSessionId).toBe("chat-1");
    expect(requirementSurfaceArgsRef.current?.chatSession).toBeNull();
  });

  it("passes null when no session is selected", () => {
    controllerSessionRef.current = { currentSession: null };
    storeRef.current = { activeSessionId: null };
    renderPage("");

    expect(requirementSurfaceArgsRef.current?.chatSession).toBeNull();
  });

  it("passes the loaded row straight through so an ordinary Chat follows requirement_id=null", () => {
    const row = makeChatSession({ id: "chat-ordinary", requirement_id: null });
    controllerSessionRef.current = { currentSession: row };
    storeRef.current = { activeSessionId: row.id };
    renderPage("session=chat-ordinary");

    expect(requirementSurfaceArgsRef.current?.chatSession).toBe(row);
  });
});

describe("ChatPage archive and session transitions", () => {
  it("opens an initial deep-linked session with revealKey and no directional transition", () => {
    mockHasMessages.current = true;
    storeRef.current = { activeSessionId: "session-1" };
    renderPage("session=session-1");

    const list = screen.getByTestId("chat-message-list");
    expect(list).toHaveAttribute("data-reveal-key", "session-1");
    expect(list).toHaveAttribute("data-enter-transition", "");
  });

  it("applies the 'next' transition when archiving advances to the following thread", () => {
    mockHasMessages.current = true;
    storeRef.current = { activeSessionId: "session-1" };
    mockArchiveOutcome.current = {
      moved: true,
      targetSessionId: "session-2",
      direction: "next",
    };
    renderPage("session=session-1");

    fireEvent.click(screen.getByRole("button", { name: "archive-active-thread" }));

    expect(mockAdvanceSelectionAfterArchive).toHaveBeenCalledTimes(1);
    expect(mockArchiveSession).toHaveBeenCalledWith("session-1");
    const list = screen.getByTestId("chat-message-list");
    expect(list).toHaveAttribute("data-reveal-key", "session-2");
    expect(list).toHaveAttribute("data-enter-transition", "next");
  });

  it("applies the 'prev' transition when archiving the last thread falls back upward", () => {
    mockHasMessages.current = true;
    storeRef.current = { activeSessionId: "session-3" };
    mockArchiveOutcome.current = {
      moved: true,
      targetSessionId: "session-2",
      direction: "prev",
    };
    renderPage("session=session-3");

    fireEvent.click(screen.getByRole("button", { name: "archive-active-thread" }));

    const list = screen.getByTestId("chat-message-list");
    expect(list).toHaveAttribute("data-reveal-key", "session-2");
    expect(list).toHaveAttribute("data-enter-transition", "prev");
  });

  it("fades in the neutral select prompt when archiving the only thread on desktop", () => {
    mockHasMessages.current = true;
    storeRef.current = { activeSessionId: "session-only" };
    mockArchiveOutcome.current = {
      moved: true,
      targetSessionId: null,
      direction: null,
    };
    renderPage("session=session-only");

    fireEvent.click(screen.getByRole("button", { name: "archive-active-thread" }));

    const prompt = screen.getByText("Pick a conversation, or start a new one with +");
    expect(prompt.parentElement?.className).toContain("animate-chat-enter-fade");
  });

  describe("under reduced motion", () => {
    function archiveOnlyThread() {
      mockHasMessages.current = true;
      storeRef.current = { activeSessionId: "session-only" };
      mockArchiveOutcome.current = { moved: true, targetSessionId: null, direction: null };
      renderPage("session=session-only");
      fireEvent.click(screen.getByRole("button", { name: "archive-active-thread" }));
      return screen.getByText("Pick a conversation, or start a new one with +").parentElement!;
    }
    afterEach(() => {
      useAppearanceStore.getState().reset();
      vi.unstubAllGlobals();
    });

    it("shows the select prompt at once with the Appearance Reduce motion switch", () => {
      useAppearanceStore.getState().set({ reduceMotion: true });
      expect(archiveOnlyThread().className).not.toMatch(/animate-chat-enter/);
    });

    it("shows the select prompt at once with the system reduced-motion setting", () => {
      vi.stubGlobal("matchMedia", vi.fn((query: string) => ({
        matches: query === "(prefers-reduced-motion: reduce)",
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })));
      expect(archiveOnlyThread().className).not.toMatch(/animate-chat-enter/);
    });
  });

  it("applies a gentle fade when selecting another thread directly", () => {
    mockHasMessages.current = true;
    storeRef.current = { activeSessionId: "session-1" };
    mockSelectSession.mockImplementationOnce((s: { id: string }) => {
      mockSetActiveSession(s.id);
    });
    renderPage("session=session-1");

    fireEvent.click(screen.getByRole("button", { name: "select-thread" }));

    const list = screen.getByTestId("chat-message-list");
    expect(list).toHaveAttribute("data-reveal-key", "session-9");
    expect(list).toHaveAttribute("data-enter-transition", "fade");
  });

  it("returns to the thread list without advancing when archiving in compact layout", () => {
    layout.width = FOLD_INNER_PORTRAIT;
    mockHasMessages.current = true;
    mockCurrentSession.current = { id: "session-1", agent_id: "agent-1" };
    storeRef.current = { activeSessionId: "session-1" };
    renderPage("session=session-1");

    fireEvent.click(screen.getByRole("button", { name: "archive-from-header" }));

    expect(mockSetActiveSession).toHaveBeenCalledWith(null);
    expect(mockArchiveSession).toHaveBeenCalledWith("session-1");
    expect(mockAdvanceSelectionAfterArchive).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "select-thread" })).toBeInTheDocument();
  });
});
