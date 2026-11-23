import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { intake, notificationArgs, notify, poll } from "./workpartner-adapter.mjs";
import { PartnerState } from "./workpartner-state.mjs";

const execute = promisify(execFile);
const adapter = fileURLToPath(new URL("./workpartner-adapter.mjs", import.meta.url));
const serverDir = fileURLToPath(new URL("../../../server/", import.meta.url));
const fakeToken = "mst_local_fixture";

async function fixture(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "multica-shared-intake-"));
  const requests = [];
  const events = [];
  const byRef = new Map();
  let lookup = [200, { identities: [{ user_id: "user-1", external_id: "alice@example.com" }] }];
  let onCreate;
  let bindResult;
  const server = http.createServer(async (req, res) => {
    let raw = "";
    for await (const part of req) raw += part;
    const body = raw ? JSON.parse(raw) : null;
    const url = new URL(req.url, "http://localhost");
    requests.push({ path: url.pathname, after: url.searchParams.get("after"), headers: req.headers, body });
    let result;
    if (url.pathname.endsWith("/requirement-requests")) {
      if (!byRef.has(body.externalRef)) byRef.set(body.externalRef, "req-" + (byRef.size + 1));
      const id = byRef.get(body.externalRef);
      result = onCreate ? await onCreate(body, id) : [201, { id, chatSessionId: "chat-" + id }];
    } else if (url.pathname.endsWith("/events/requirements")) {
      const page = events.filter((ev) => ev.seq > Number(url.searchParams.get("after"))).slice(0, 50);
      result = [200, { events: page, next_cursor: String(page.at(-1)?.seq ?? url.searchParams.get("after")) }];
    } else if (url.pathname.endsWith("/external-identities/lookup")) result = lookup;
    else if (url.pathname.endsWith("/external-identities/bind-tokens")) result = bindResult ?? [201, { bind_url: "https://example.test/auth/bind?token=fixture" }];
    else result = [404, {}];
    res.writeHead(result[0], { "Content-Type": "application/json" }).end(JSON.stringify(result[1]));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = `http://127.0.0.1:${server.address().port}`;
  const cfg = {
    server: address, multicaServer: address, token: fakeToken, workspaceId: "ws", provider: "popo",
    robotName: "Partner A", notifyTarget: "a", stateDatabase: path.join(dir, "a.sqlite"),
    notifyConfig: path.join(dir, "notify.json"), defaultTarget: { type: "agent", id: "agent-A" },
  };
  fs.writeFileSync(cfg.notifyConfig, JSON.stringify({ version: 1, defaultTarget: "b", targets: {
    a: { robotName: "Partner A", receiver: "1111" }, b: { robotName: "Partner B", receiver: "2222" },
  } }));
  const configFile = path.join(dir, "adapter.json");
  fs.writeFileSync(configFile, JSON.stringify(cfg));
  const state = new PartnerState(cfg);
  t.after(async () => {
    state.close();
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
    fs.rmSync(dir, { recursive: true, force: true });
  });
  const invoke = (...args) => execute(process.execPath, [adapter, ...args, "--config", configFile], {
    env: { ...process.env, MULTICA_SERVICE_TOKEN: fakeToken }, timeout: 20000,
  });
  function event(id, externalRef, action = "opened") {
    const seq = events.length + 1;
    const ev = { id: "ev-" + seq, seq, action, requirement_id: id, notifications_managed_externally: true,
      requirement: { external_ref: externalRef, chat_url: address + "/chat" }, to_state: action,
      entity_refs: action === "blocked" ? { target_user_id: "user-1" } : {} };
    events.push(ev);
    return ev;
  }
  return { cfg, state, requests, byRef, events, event, configFile, invoke, dir,
    creating: (fn) => { onCreate = fn; }, lookingUp: (result) => { lookup = result; }, binding: (result) => { bindResult = result; } };
}

const flags = (id) => ({ sender: "alice@example.com", "event-id": id, idea: "Idea " + id });
const group = (id) => ({ ...flags(id), "chat-type": "group", "chat-id": "12345" });
const capture = (list) => async (_cfg, delivery, dry) => { list.push({ ...delivery, dry }); };

test("persist intent before create and reuse original routing and payload after losing its response", async (t) => {
  const f = await fixture(t);
  const started = Promise.withResolvers();
  const release = Promise.withResolvers();
  f.creating(async (body, id) => {
    f.event(id, body.externalRef);
    started.resolve();
    await release.promise;
    return [503, { error: "response unavailable" }];
  });
  const first = intake(f.cfg, f.state, group("A"));
  await started.promise;
  const sent = [];
  await poll(f.cfg, f.state, true, capture(sent));
  assert.equal(f.state.cursor(), "0");
  assert.equal(f.state.pending().length, 0);
  await poll(f.cfg, f.state, false, capture(sent));
  assert.deepEqual(sent.map(({ receiver, dry }) => [receiver, dry]), [["12345", true], ["12345", false]]);
  release.resolve();
  await assert.rejects(first, /503/);
  f.creating((_body, id) => [201, { id }]);
  const changed = { ...f.cfg, defaultTarget: { type: "squad", id: "different" } };
  const retried = await intake(changed, f.state, group("A"));
  assert.equal(retried.requirementId, "req-1");
  const creates = f.requests.filter((r) => r.path.endsWith("/requirement-requests"));
  assert.deepEqual(creates[0].body, creates[1].body);
  assert.equal(creates[0].headers["idempotency-key"], creates[1].headers["idempotency-key"]);
  assert.equal(f.byRef.size, 1);
  await assert.rejects(intake(changed, f.state, { ...group("A"), idea: "different input" }), /event ID/);
  await assert.rejects(intake(changed, f.state, { ...group("A"), "event-id": "" }), /--event-id/);
});

test("concurrent intake processes preserve every route and another work partner skips them", async (t) => {
  const f = await fixture(t);
  const ids = ["one", "two", "three", "four"];
  await Promise.all(ids.map((id) => f.invoke("intake", "--sender", id + "@example.com", "--idea", id, "--event-id", id)));
  assert.equal(f.byRef.size, ids.length);
  for (const [ref, id] of f.byRef) f.event(id, ref);
  f.event("somebody-elses-req", "somebody-elses-ref");
  const second = { ...f.cfg, robotName: "Partner B", notifyTarget: "b", stateDatabase: path.join(f.dir, "b.sqlite") };
  const stateB = new PartnerState(second);
  try {
    const other = [];
    await poll(second, stateB, false, capture(other));
    assert.equal(other.length, 0);
  } finally {
    stateB.close();
  }
  const sent = [];
  await poll(f.cfg, f.state, false, capture(sent));
  assert.deepEqual(sent.map((x) => x.receiver).sort(), ids.map((id) => id + "@example.com").sort());
  assert.throws(() => new PartnerState({ ...f.cfg, robotName: "Partner B" }), /different server, workspace, provider or work partner/);
});

test("failed and missing bindings stay pending, while unrelated notifications and later retries proceed", async (t) => {
  const f = await fixture(t);
  await intake(f.cfg, f.state, group("first"));
  const [[ref, id]] = f.byRef;
  f.event(id, ref, "blocked");
  f.event(id, ref, "in_review");
  const sent = [];
  for (const result of [[503, { error: "temporary" }], [200, { identities: [] }]]) {
    f.lookingUp(result);
    await assert.rejects(poll(f.cfg, f.state, false, capture(sent)), /Event ev-1/);
    assert.equal(f.state.cursor(), "2");
    assert.deepEqual(f.state.pending().map((x) => x.eventId), ["ev-1"]);
  }
  assert.deepEqual(sent.map((x) => x.receiver), ["12345"]);
  f.lookingUp([200, { identities: [{ user_id: "user-1", external_id: "alice@example.com" }] }]);
  await assert.rejects(poll(f.cfg, f.state, false, async () => { throw new Error("receipt unknown"); }), /receipt unknown/);
  assert.equal(f.state.pending()[0].receiver, "alice@example.com");
  await poll(f.cfg, f.state, false, capture(sent));
  assert.deepEqual(sent.map((x) => x.receiver), ["12345", "alice@example.com"]);
  assert.equal(f.state.pending().length, 0);
  f.event(id, ref, "blocked");
  await poll(f.cfg, f.state, false, capture(sent));
  const key = (cfg, d) => { const args = notificationArgs(cfg, d, false); return args[args.indexOf("--idempotency-key") + 1]; };
  assert.notEqual(key(f.cfg, sent[1]), key(f.cfg, sent[2]));
  assert.equal(key(f.cfg, sent[1]), key(f.cfg, { ...sent[1] }));
  assert.notEqual(key(f.cfg, sent[1]), key({ ...f.cfg, robotName: "Partner B" }, sent[1]));
});

test("work partner selection and message options pass the checkout CLI's actual dry-run", async (t) => {
  const f = await fixture(t);
  const args = notificationArgs(f.cfg, { eventId: "ev-1", receiver: "12345", title: "Requirement opened", message: "Fixture text", url: f.cfg.server + "/chat" }, true);
  const { stdout } = await execute("go", ["run", "./cmd/multica", ...args], { cwd: serverDir, timeout: 180000 });
  const output = JSON.parse(stdout);
  assert.equal(output.dryRun, true);
  assert.equal(output.target.robotName, "Partner A");
  assert.equal(output.target.receiver, "12345");
  assert.equal(output.notification.message, "Fixture text");
  fs.writeFileSync(f.configFile, JSON.stringify({ ...f.cfg, notifyTarget: "b" }));
  await assert.rejects(f.invoke("intake", "--sender", "alice@example.com", "--event-id", "one", "--idea", "one"), /must name work partner/);
  assert.equal(f.requests.length, 0);
});

test("DM linking reports bind-token errors and group conversations receive only a DM prompt", async (t) => {
  const f = await fixture(t);
  f.creating(() => [403, { code: "external_identity_not_bound" }]);
  assert.equal((await intake(f.cfg, f.state, group("G"))).action, "prompt_dm_to_bind");
  f.binding([429, { code: "bind_token_rate_limited" }]);
  await assert.rejects(intake(f.cfg, f.state, flags("D")), /429/);
  f.binding([201, { bind_url: "https://example.test/auth/bind?token=fixture" }]);
  assert.equal((await intake(f.cfg, f.state, flags("D"))).action, "send_dm_bind_link");
  assert.equal(f.requests.filter((r) => r.path.endsWith("/bind-tokens")).length, 2);
});

test("overlapping polls retain the newer cursor and replay frozen delivery arguments", async (t) => {
  const f = await fixture(t);
  await intake(f.cfg, f.state, flags("one"));
  const [[ref, id]] = f.byRef;
  f.event(id, ref);
  const entered = Promise.withResolvers();
  const release = Promise.withResolvers();
  const captured = [];
  const first = poll(f.cfg, f.state, false, async (_cfg, item) => {
    captured.push(item);
    entered.resolve();
    await release.promise;
  });
  await entered.promise;
  f.event(id, ref, "in_review");
  await poll(f.cfg, f.state, false, capture(captured));
  release.resolve();
  await first;
  assert.equal(f.state.cursor(), "2");
  assert.deepEqual(captured.map((item) => item.eventId), ["ev-1", "ev-1", "ev-2"]);
  const [one, replay] = captured;
  assert.deepEqual(notificationArgs(f.cfg, one, false), notificationArgs(f.cfg, replay, false));
  assert.equal(f.state.pending().length, 0);
});

test("first-use import preserves the previous cursor and ownership across a replay", async (t) => {
  const f = await fixture(t);
  const cfg = { ...f.cfg, stateDatabase: path.join(f.dir, "import.sqlite"),
    stateFile: path.join(f.dir, "old-routes.json"), cursorFile: path.join(f.dir, "old-cursor") };
  const route = { robotName: "Partner A", chatType: "group", chatId: "12345", requesterExternalId: "alice@example.com", createdAt: "yesterday" };
  fs.writeFileSync(cfg.stateFile, JSON.stringify({ "req-1": route }));
  fs.writeFileSync(cfg.cursorFile, "1\n");
  const preview = new PartnerState(cfg, true);
  assert.equal(preview.cursor(), "1");
  assert.deepEqual(preview.handoffStatus().map((row) => ({ ...row })), [{ requirement_id: "req-1", observed_events: 0 }]);
  preview.close();
  assert.equal(fs.existsSync(cfg.stateDatabase), false);
  const imported = new PartnerState(cfg);
  try {
    f.event("req-1", "old-ref");
    f.event("req-1", "old-ref");
    const sent = [];
    await poll(cfg, imported, false, capture(sent));
    assert.deepEqual(sent.map((item) => [item.eventId, item.receiver]), [["ev-2", "12345"]]);
    f.creating((_body, id) => [409, { code: "requirement_source_already_exists", existing_requirement_id: id }]);
    await intake(cfg, imported, group("existing"));
    assert.equal(imported.cursor(), "2");
  } finally {
    imported.close();
  }
  assert.equal(fs.readFileSync(cfg.cursorFile, "utf8"), "1\n");
});

test("historical and unmarked events remain with the previous owner after a handoff", async (t) => {
  const f = await fixture(t);
  await intake(f.cfg, f.state, group("existing"));
  const [[ref, id]] = f.byRef;
  const old = f.event(id, ref);
  old.notifications_managed_externally = false;
  const unknown = f.event(id, ref);
  delete unknown.notifications_managed_externally;
  unknown.requirement.notifications_managed_externally = true; // Previous APIs exposed only current requirement ownership.
  const sent = [];
  await poll(f.cfg, f.state, true, capture(sent));
  assert.deepEqual(f.state.handoffStatus(), []);
  await poll(f.cfg, f.state, false, capture(sent));
  assert.deepEqual(sent, []);
  assert.equal(f.state.cursor(), "2");
  assert.deepEqual(JSON.parse((await f.invoke("handoff-status")).stdout), [{ requirement_id: id, observed_events: 2 }]);
  const replay = f.event(id, ref);
  replay.id = old.id;
  f.event(id, ref);
  await poll(f.cfg, f.state, false, capture(sent));
  assert.deepEqual(sent.map((v) => v.eventId), ["ev-4"]);
});

test("the first poll after a handoff sends only events written under the new owner", async (t) => {
  const f = await fixture(t);
  await intake(f.cfg, f.state, group("handoff"));
  const [[ref, id]] = f.byRef;
  const before = f.event(id, ref, "opened");
  before.notifications_managed_externally = false;
  const after = f.event(id, ref, "in_review");

  // The partner was offline throughout the transfer and reads both events on its first page.
  assert.equal(f.state.cursor(), "0");
  const sent = [];
  await poll(f.cfg, f.state, false, capture(sent));
  assert.deepEqual(sent.map((event) => event.eventId), [after.id]);
  assert.equal(f.state.cursor(), "2");
  assert.deepEqual(f.state.handoffStatus().map((row) => ({ ...row })), [{ requirement_id: id, observed_events: 1 }]);
});

test("sender selection is pinned when the deployment rotates the notification file during a send", async (t) => {
  const f = await fixture(t);
  let snapshot;
  notify(f.cfg, { eventId: "e", receiver: "888", title: "Title", message: "Message" }, true, (_bin, args) => {
    fs.writeFileSync(f.cfg.notifyConfig, JSON.stringify({ version: 1, defaultTarget: "a", targets: { a: { robotName: "Other", receiver: "777" } } }));
    snapshot = args[args.indexOf("--config") + 1];
    const targetName = args[args.indexOf("--target") + 1];
    assert.equal(JSON.parse(fs.readFileSync(snapshot, "utf8")).targets[targetName].robotName, "Partner A");
  });
  assert.equal(fs.existsSync(snapshot), false);
});

test("non-popo providers preserve case-sensitive external sender IDs", async (t) => {
  const f = await fixture(t);
  const customCfg = {
    ...f.cfg,
    provider: "custom",
    stateDatabase: path.join(f.dir, "custom.sqlite"),
  };
  const customState = new PartnerState(customCfg);
  try {
    const created = await intake(customCfg, customState, {
      sender: "User_AbC123",
      "chat-type": "direct",
      "event-id": "case-evt",
      idea: "Keep exact case",
    });
    assert.equal(created.route.requesterExternalId, "User_AbC123");
    assert.equal(f.requests[0].headers["x-act-as-external-id"], "User_AbC123");
  } finally {
    customState.close();
  }
});
