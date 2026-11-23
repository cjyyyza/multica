# POPO work partner intake and notifications

The host passes a verified POPO message to this adapter. The adapter submits a native requirement as the linked member, then routes lifecycle notifications to the original conversation or the specific person asked to unblock the work. Reviewers use the Multica links for clarification, approval and acceptance.

## Configure a partner

Use Node.js 22.13 or later for its built-in SQLite module and install the Multica CLI on the host with the partner's POPO CLI login. Give the host account a private, writable local directory for its database and delivery receipts.

1. In **Settings → Service tokens**, create a token with `identities:bind`, `identities:read`, `requirements:write` and `events:read`. Export it as `MULTICA_SERVICE_TOKEN`.
2. Copy [config.example.json](config.example.json) into your deployment configuration. Set the Multica server, workspace, agent or squad, and a separate `stateDatabase` for each work partner. Relative file paths resolve from this configuration file.
3. Set `notifyConfig` to a deployment [notification configuration](../../workpartner-notifications/notify.example.json). Add a named target for each partner. Set the adapter's `notifyTarget` to that target's key and `robotName` to its exact POPO work partner name. A/B may share the notification configuration. Each send selects its partner's named target and supplies the event's receiver.

## Submit an incoming message

Pass the sender, conversation, stable event ID and message from the verified host event. A redelivery uses the same event ID and conversation. The adapter saves the original request and route before contacting Multica. If the HTTP response is lost or the configured default agent changes, retrying the original event reuses its saved payload and idempotency key.

```bash
node workpartner-adapter.mjs intake --config /etc/multica/partner-a.json \
  --sender alice@corp.example --chat-type group --chat-id 123456 \
  --event-id msg-001 --idea "Add weekly export to the dashboard"
```

For a group with an unlinked sender, relay the `prompt_dm_to_bind` prompt. In a direct conversation, send the `send_dm_bind_link` response's `bind_url` privately to the verified sender. Once the member confirms the link in Multica, redeliver the original intake event. A rate limit or service error returns a failing exit status so the host can retry.

## Deliver updates

```bash
node workpartner-adapter.mjs poll --config /etc/multica/partner-a.json --dry-run
node workpartner-adapter.mjs poll --config /etc/multica/partner-a.json
```

Run `poll` periodically. Each invocation reads up to 50 workspace events and also retries this partner's pending deliveries. Preview prints the CLI's dry-run result and leaves the saved cursor and pending deliveries intact.

Each real poll saves its owned notifications and cursor in one local transaction. A new requirement is recognized by its saved external reference even if the creating HTTP call is still in progress. Blocked notifications resolve the specific target member's binding. Failed lookups, missing bindings and delivery failures remain pending while other notifications proceed. The command reports each failure and exits nonzero. Link the member or restore the service and run the same poll again.

The delivery key identifies the partner, event and destination. The CLI records its receipts beside the database in `<stateDatabase>.deliveries`. If the CLI reports an unknown outcome, verify the message at its POPO destination and use `multica notify confirm-delivery` with the same `--config`, `--target` and `--state-dir` and the verified message ID. The next poll then recovers the receipt. Back up this directory and the database together. Use a single durable host per partner.

### Import an existing sample installation

Stop the previous adapter. Keep its original `stateFile` and `cursorFile` entries in the configuration, add `notifyTarget`, and choose a new `stateDatabase`. On the first real invocation the adapter imports the known routes and cursor atomically. Existing JSON and cursor files remain available for inspection. Previously skipped or preview-consumed events require independent delivery reconciliation.

Service-token intake assigns notification ownership to the external partner. A local route for an older requirement only identifies its original conversation. Each event records who owned notifications when it was written. The adapter holds events assigned to Multica and events from older servers without an event-level ownership flag for reconciliation. An event created before a handoff stays with the original sender even if the partner first reads it after the handoff.

Run `node workpartner-adapter.mjs handoff-status --config /etc/multica/partner-a.json` to list the exact locally known requirement IDs and held event counts. Give this list to the workspace administrator. For each transfer, verify the local route and reconcile the old bridge's outstanding deliveries and receipts. Transfer only the confirmed IDs. The adapter uses the saved routes for events written under the new owner.

A database operator can transfer a verified native requirement with this statement in `psql`. Set the `workspace_id` and `requirement_id` variables to the confirmed pair. The returned ID identifies the requirement whose future notifications changed ownership.

```sql
UPDATE requirement
SET notifications_managed_externally = TRUE
WHERE workspace_id = :'workspace_id'::uuid AND id = :'requirement_id'::uuid
  AND source_host = 'multica' AND NOT notifications_managed_externally
RETURNING id;
```

## Verify locally

From the repository root run `node --test examples/popo-workpartner/shared-intake/workpartner-adapter.test.mjs`. The tests use a loopback Multica server and call the checkout's Go CLI in dry-run mode to validate the named sender, recipient and message options.
