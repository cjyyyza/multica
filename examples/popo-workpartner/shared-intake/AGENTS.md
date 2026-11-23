# Upper-layer POPO work partner instructions

The host integrates POPO with Multica's workspace service token and standard APIs.

- Obtain the sender, conversation type, conversation ID and stable event ID from the verified inbound POPO event. Keep user/model text confined to the idea. Retries of a message reuse its original metadata.
- Send a binding link privately to its verified sender. In a group, prompt them to contact the partner directly. Resume the original intake when they finish linking their account.
- Keep each partner's trusted route, frozen intake payload, feed cursor and pending deliveries in its configured local SQLite database. Select its explicit named CLI notification target and preserve its receipt directory across restarts.
- Route a blocked question to its target member. Preserve unbound or temporarily undeliverable notifications until the target can receive them. Direct members to the Multica link for decisions.
- Deliver events for locally owned routes when the event's own `notifications_managed_externally` flag is true. Reconcile observed events with the previous owner and give the workspace administrator exact local requirement IDs for any handoff.
