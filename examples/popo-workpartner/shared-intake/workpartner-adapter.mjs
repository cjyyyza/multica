#!/usr/bin/env node
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { parseArgs } from "node:util";
import { pathToFileURL } from "node:url";
import { PartnerState, validCursor } from "./workpartner-state.mjs";

const digest = (parts) => createHash("sha256").update(JSON.stringify(parts)).digest("hex");

function required(value, name) {
  if (typeof value !== "string" || !value.trim()) throw new Error(`${name} is required`);
  return value.trim();
}

function checkNotifyTarget(cfg) {
  const json = fs.readFileSync(cfg.notifyConfig, "utf8");
  const target = JSON.parse(json).targets?.[cfg.notifyTarget];
  if (!target || target.robotName !== cfg.robotName) {
    throw new Error(`Notify target ${cfg.notifyTarget} must name work partner ${cfg.robotName}`);
  }
  return json;
}

function loadConfig(file, offline) {
  const configPath = path.resolve(required(file, "--config"));
  const cfg = JSON.parse(fs.readFileSync(configPath, "utf8"));
  for (const key of ["workspaceId", "provider", "robotName", "notifyTarget", "multicaServer", "notifyConfig"]) {
    required(cfg[key], key);
  }
  cfg.server = cfg.multicaServer.replace(/\/+$/, "");
  cfg.stateDatabase ??= cfg.stateFile ? `${cfg.stateFile}.sqlite` : undefined;
  required(cfg.stateDatabase, "stateDatabase");
  for (const key of ["notifyConfig", "stateDatabase", "stateFile", "cursorFile"]) {
    if (cfg[key]) cfg[key] = path.resolve(path.dirname(configPath), cfg[key]);
  }
  if (!offline) {
    cfg.token = required(process.env.MULTICA_SERVICE_TOKEN, "MULTICA_SERVICE_TOKEN");
    if (!cfg.token.startsWith("mst_")) throw new Error("Expected a workspace service token");
    checkNotifyTarget(cfg);
  }
  return cfg;
}

async function api(cfg, method, endpoint, body, headers = {}) {
  const res = await fetch(`${cfg.server}/api/workspaces/${encodeURIComponent(cfg.workspaceId)}${endpoint}`, {
    method,
    headers: { Authorization: `Bearer ${cfg.token}`, ...(body && { "Content-Type": "application/json" }), ...headers },
    body: body && JSON.stringify(body),
  });
  const data = await res.json();
  if (!res.ok) {
    const error = new Error(`${method} ${endpoint} returned ${res.status}: ${data.code ?? data.error ?? res.statusText}`);
    error.code = data.code;
    error.status = res.status;
    error.response = data;
    throw error;
  }
  return data;
}

async function bindingInstructions(cfg, route) {
  if (route.chatType === "group") {
    return { action: "prompt_dm_to_bind", message: "Please DM this work partner to link your Multica account first." };
  }
  const result = await api(cfg, "POST", "/external-identities/bind-tokens", {
    provider: cfg.provider, external_id: route.requesterExternalId,
  });
  if (result.bound === true) return { action: "retry_intake", message: "Account linked. Retry the original event." };
  required(result.bind_url, "bind_url in binding response");
  return { action: "send_dm_bind_link", response: result };
}

export async function intake(cfg, state, flags) {
  const rawSender = required(flags.sender, "--sender");
  // Only POPO accounts are case-insensitive; other providers preserve exact case.
  const sender = cfg.provider.toLowerCase() === "popo" ? rawSender.toLowerCase() : rawSender;
  const eventId = required(flags["event-id"], "--event-id");
  const idea = required(flags.idea, "--idea");
  const chatType = flags["chat-type"] ?? "direct";
  if (!["direct", "group"].includes(chatType)) throw new Error("Expected direct or group for --chat-type");
  const chatId = chatType === "group" ? required(flags["chat-id"], "--chat-id") : (flags["chat-id"] ?? sender);
  if (chatType === "group" && !/^[0-9]+$/.test(chatId)) throw new Error("Expected a numeric POPO group ID");
  const key = digest(["v1", cfg.workspaceId, cfg.robotName, chatType, chatId, sender, eventId]);
  const route = { robotName: cfg.robotName, chatType, chatId, requesterExternalId: sender };
  const target = cfg.defaultTarget;
  if (!["agent", "squad"].includes(target?.type)) throw new Error("defaultTarget.type must be agent or squad");
  // Persist the verified origin and original payload before Multica can publish the opened event.
  const request = state.reserveRequest({
    externalRef: `${cfg.provider}:v1:${key}`, idea, [target.type + "Id"]: required(target.id, "defaultTarget.id"),
  }, route);
  let result;
  try {
    result = await api(cfg, "POST", "/requirement-requests", request, {
      "X-Act-As-Provider": cfg.provider, "X-Act-As-External-ID": sender, "Idempotency-Key": `ext-req-${key.slice(0, 32)}`,
    });
  } catch (error) {
    if (error.status === 403 && error.code === "external_identity_not_bound") return bindingInstructions(cfg, route);
    if (error.status !== 409 || error.code !== "requirement_source_already_exists" || !error.response.existing_requirement_id) throw error;
    result = { id: error.response.existing_requirement_id };
  }
  const id = required(result.id, "id in requirement response");
  state.linkRequirement(request.externalRef, id);
  return { action: "created", requirementId: id, chatSessionId: result.chatSessionId, route };
}

function deliveries(state, events) {
  const found = [];
  for (const ev of events) {
    required(ev.requirement_id, "event requirement ID");
    const route = state.routeFor(ev);
    if (!route) continue;
    const eventId = required(ev.id, "event ID");
    // Ownership is frozen when the event is written, including events first read after a handoff.
    if (ev.notifications_managed_externally !== true || state.previouslyObserved(eventId)) {
      console.error(`Requirement ${ev.requirement_id}, event ${eventId}: previous or unconfirmed notification owner; retained for handoff review`);
      found.push({ eventId, requirementId: ev.requirement_id, previousOwner: true });
      continue;
    }
    const action = required(ev.action, "event action");
    const targetUser = action === "blocked" ? required(ev.entity_refs?.target_user_id, "blocked target user") : null;
    found.push({
      eventId, targetUser, receiver: targetUser ? null : (route.chatType === "group" ? route.chatId : route.requesterExternalId),
      title: `Requirement ${action}`,
      message: `State: ${ev.to_state || ev.requirement?.state || "unknown"} (req ${ev.requirement_id})`,
      url: ev.requirement?.issue_url || ev.requirement?.chat_url || "",
    });
  }
  return found;
}

async function resolveReceiver(cfg, targetUser) {
  const result = await api(cfg, "POST", "/external-identities/lookup", { provider: cfg.provider, user_ids: [targetUser] });
  const identity = result.identities?.find((row) => row.user_id === targetUser);
  if (!identity?.external_id) throw new Error(`No ${cfg.provider} binding for target user ${targetUser}`);
  return identity.external_id;
}

export function notificationArgs(cfg, delivery, dryRun) {
  const { eventId, receiver, title, message, url } = delivery;
  const key = digest([cfg.server, cfg.workspaceId, cfg.provider, cfg.robotName, eventId, receiver]);
  const args = ["notify", "send", "--config", cfg.notifyConfig, "--target", cfg.notifyTarget,
    "--state-dir", `${cfg.stateDatabase}.deliveries`, "--receiver", receiver,
    "--idempotency-key", key, "--event", "requirement_update", "--title", title, "--message", message];
  if (url) args.push("--url", url);
  if (dryRun) args.push("--dry-run");
  return args;
}

export function notify(cfg, delivery, dryRun, execute = execFileSync) {
  const settings = checkNotifyTarget(cfg);
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "multica-partner-notify-"));
  const snapshot = path.join(dir, "notify.json");
  try {
    // Bind the send to the same config bytes we verified, even during a config rollout.
    fs.writeFileSync(snapshot, settings, { mode: 0o600 });
    execute("multica", notificationArgs({ ...cfg, notifyConfig: snapshot }, delivery, dryRun), { stdio: "inherit" });
  } finally {
    fs.rmSync(snapshot, { force: true });
    fs.rmdirSync(dir);
  }
}

export async function poll(cfg, state, dryRun, send = notify) {
  const after = state.cursor();
  const errors = [];
  let preview = [];
  try {
    const page = await api(cfg, "GET", `/events/requirements?after=${encodeURIComponent(after)}&limit=50`);
    if (!Array.isArray(page.events) || !validCursor(page.next_cursor) || BigInt(page.next_cursor) < BigInt(after)) {
      throw new Error("Invalid requirement event page");
    }
    if (dryRun) preview = deliveries(state, page.events);
    else state.capture(after, page, () => deliveries(state, page.events));
  } catch (error) {
    errors.push(error.message);
  }

  const pending = new Map(state.pending().map((item) => [item.eventId, item]));
  for (const item of preview) {
    if (!item.previousOwner && !pending.has(item.eventId)) pending.set(item.eventId, item);
  }
  for (const item of pending.values()) {
    try {
      let receiver = item.receiver;
      if (!receiver) {
        receiver = await resolveReceiver(cfg, item.targetUser);
        if (!dryRun) receiver = state.lockReceiver(item.eventId, receiver);
      }
      if (!receiver) continue; // Another poll already recorded delivery.
      await send(cfg, { ...item, receiver }, dryRun);
      if (!dryRun) state.delivered(item.eventId);
    } catch (error) {
      errors.push(`Event ${item.eventId}: ${error.message}`);
    }
  }
  if (errors.length) throw new Error(errors.join("\n"));
}

async function main(argv) {
  const [command, ...args] = argv;
  const { values } = parseArgs({ args, options: {
    config: { type: "string" }, sender: { type: "string" }, idea: { type: "string" },
    "event-id": { type: "string" }, "chat-type": { type: "string" }, "chat-id": { type: "string" },
    "dry-run": { type: "boolean" },
  } });
  if (!["intake", "poll", "handoff-status"].includes(command) || (command !== "poll" && values["dry-run"])) {
    throw new Error("Usage: workpartner-adapter.mjs <intake|poll|handoff-status> --config <path> (poll supports --dry-run)");
  }
  const cfg = loadConfig(values.config, command === "handoff-status");
  const dryRun = values["dry-run"] ?? false;
  const state = new PartnerState(cfg, dryRun || command === "handoff-status");
  try {
    if (command === "intake") console.log(JSON.stringify(await intake(cfg, state, values)));
    else if (command === "handoff-status") console.log(JSON.stringify(state.handoffStatus()));
    else await poll(cfg, state, dryRun);
  } finally {
    state.close();
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(path.resolve(process.argv[1])).href) {
  main(process.argv.slice(2)).catch((error) => { console.error(error.message); process.exitCode = 1; });
}
