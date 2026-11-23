import fs from "node:fs";
import path from "node:path";
import { DatabaseSync } from "node:sqlite";

function readIfPresent(file) {
  try {
    return fs.readFileSync(file, "utf8");
  } catch (error) {
    if (error.code !== "ENOENT") throw error;
    return undefined;
  }
}

export function validCursor(value) {
  return typeof value === "string" && /^(0|[1-9][0-9]*)$/.test(value);
}

export class PartnerState {
  constructor(config, preview = false) {
    // A preview of a new installation has no owned routes or pending deliveries.
    const existing = fs.existsSync(config.stateDatabase);
    if (!preview) {
      fs.mkdirSync(path.dirname(config.stateDatabase), { recursive: true, mode: 0o700 });
      fs.closeSync(fs.openSync(config.stateDatabase, "a", 0o600));
    }
    this.db = new DatabaseSync(preview && !existing ? ":memory:" : config.stateDatabase, {
      readOnly: preview && existing,
    });
    this.db.exec("PRAGMA busy_timeout = 10000");
    const identity = JSON.stringify([config.server, config.workspaceId, config.provider, config.robotName]);
    try {
      if (!preview || !existing) {
        this.transaction(() => {
          this.db.exec(`
            CREATE TABLE IF NOT EXISTS partner (id INTEGER PRIMARY KEY, identity TEXT NOT NULL, cursor TEXT NOT NULL);
            CREATE TABLE IF NOT EXISTS routes (
              external_ref TEXT UNIQUE, requirement_id TEXT UNIQUE, request TEXT, route TEXT NOT NULL
            );
            CREATE TABLE IF NOT EXISTS pending (event_id TEXT PRIMARY KEY, delivery TEXT NOT NULL, receiver TEXT);
            CREATE TABLE IF NOT EXISTS handoff_requirements (requirement_id TEXT PRIMARY KEY);
            CREATE TABLE IF NOT EXISTS previous_owner_events (event_id TEXT PRIMARY KEY, requirement_id TEXT NOT NULL);
          `);
          if (!this.db.prepare("SELECT id FROM partner WHERE id = 1").get()) {
            const cursor = this.importPreviousState(config);
            this.db.prepare("INSERT INTO partner VALUES (1, ?, ?)").run(identity, cursor);
          }
        });
      }
      if (this.db.prepare("SELECT identity FROM partner WHERE id = 1").get()?.identity !== identity) {
        throw new Error("State database belongs to a different server, workspace, provider or work partner");
      }
    } catch (error) {
      this.db.close();
      throw error;
    }
  }

  // Import only on first use. The original files remain available for inspection.
  importPreviousState(config) {
    if (!config.stateFile && !config.cursorFile) return "0";
    if (!config.stateFile || !config.cursorFile) throw new Error("Migrating requires both stateFile and cursorFile");
    const previousRoutes = JSON.parse(readIfPresent(config.stateFile) ?? "{}");
    if (!previousRoutes || typeof previousRoutes !== "object" || Array.isArray(previousRoutes)) throw new Error("Invalid previous routes file");
    const insert = this.db.prepare("INSERT INTO routes (requirement_id, route) VALUES (?, ?)");
    for (const [id, route] of Object.entries(previousRoutes)) {
      if (!id || route?.robotName !== config.robotName || !["direct", "group"].includes(route.chatType) ||
          !route.chatId || !route.requesterExternalId) throw new Error("Invalid previous route for this partner");
      insert.run(id, JSON.stringify(route));
      this.db.prepare("INSERT INTO handoff_requirements VALUES (?)").run(id);
    }
    const cursor = readIfPresent(config.cursorFile)?.trim() ?? "0";
    if (!validCursor(cursor)) throw new Error("Invalid previous cursor");
    return cursor;
  }

  transaction(operation) {
    this.db.exec("BEGIN IMMEDIATE");
    try {
      const result = operation();
      this.db.exec("COMMIT");
      return result;
    } catch (error) {
      this.db.exec("ROLLBACK");
      throw error;
    }
  }

  reserveRequest(payload, route) {
    this.db.prepare(`INSERT INTO routes (external_ref, request, route) VALUES (?, ?, ?)
      ON CONFLICT (external_ref) DO NOTHING`).run(payload.externalRef, JSON.stringify(payload), JSON.stringify(route));
    const row = this.db.prepare("SELECT request FROM routes WHERE external_ref = ?").get(payload.externalRef);
    const original = JSON.parse(row.request);
    if (original.idea !== payload.idea) throw new Error("Inbound event ID was reused with a different idea");
    return original;
  }

  linkRequirement(externalRef, id) {
    this.transaction(() => {
      // A replay of an imported route supplies its previously unknown external reference.
      const previous = this.db.prepare("SELECT external_ref, route FROM routes WHERE requirement_id = ?").get(id);
      if (previous?.external_ref === null) {
        const saved = this.db.prepare("SELECT route FROM routes WHERE external_ref = ?").get(externalRef);
        const legacy = JSON.parse(previous.route);
        const current = JSON.parse(saved.route);
        if (["robotName", "chatType", "chatId", "requesterExternalId"].some((key) => legacy[key] !== current[key])) {
          throw new Error("Requirement ID belongs to a different previous route");
        }
        this.db.prepare("DELETE FROM routes WHERE requirement_id = ?").run(id);
      }
      const linked = this.db.prepare(`UPDATE routes SET requirement_id = ? WHERE external_ref = ?
        AND (requirement_id IS NULL OR requirement_id = ?)`).run(id, externalRef, id);
      if (!linked.changes) throw new Error("Requirement ID conflicts with the saved intake");
    });
  }

  cursor() {
    return this.db.prepare("SELECT cursor FROM partner WHERE id = 1").get().cursor;
  }

  routeFor(event) {
    const row = this.db.prepare(`SELECT requirement_id, route FROM routes
      WHERE requirement_id = ? OR external_ref = ?`).get(event.requirement_id, event.requirement?.external_ref ?? null);
    if (row?.requirement_id && row.requirement_id !== event.requirement_id) {
      throw new Error("Feed requirement ID conflicts with the saved intake");
    }
    return row ? JSON.parse(row.route) : null;
  }

  capture(after, page, makeDeliveries) {
    this.transaction(() => {
      // Another poll may have already captured this page while this one was fetching it.
      if (this.cursor() !== after) return;
      const insert = this.db.prepare(`INSERT INTO pending (event_id, delivery, receiver) VALUES (?, ?, ?)
        ON CONFLICT (event_id) DO NOTHING`);
      for (const delivery of makeDeliveries()) {
        if (delivery.previousOwner) {
          this.db.prepare("INSERT OR IGNORE INTO handoff_requirements VALUES (?)").run(delivery.requirementId);
          this.db.prepare("INSERT OR IGNORE INTO previous_owner_events VALUES (?, ?)").run(delivery.eventId, delivery.requirementId);
          continue;
        }
        insert.run(delivery.eventId, JSON.stringify(delivery), delivery.receiver);
      }
      this.db.prepare("UPDATE partner SET cursor = ? WHERE id = 1").run(page.next_cursor);
    });
  }

  previouslyObserved(eventId) {
    return !!this.db.prepare("SELECT 1 FROM previous_owner_events WHERE event_id = ?").get(eventId);
  }

  handoffStatus() {
    return this.db.prepare(`SELECT h.requirement_id, COUNT(e.event_id) AS observed_events FROM handoff_requirements AS h
      LEFT JOIN previous_owner_events AS e ON h.requirement_id = e.requirement_id
      GROUP BY h.requirement_id ORDER BY h.requirement_id`).all();
  }

  pending() {
    return this.db.prepare("SELECT delivery, receiver FROM pending ORDER BY rowid").all()
      .map((row) => ({ ...JSON.parse(row.delivery), receiver: row.receiver }));
  }

  lockReceiver(eventId, receiver) {
    // Concurrent workers must reuse the first chosen destination on every retry.
    return this.db.prepare(`UPDATE pending SET receiver = COALESCE(receiver, ?)
      WHERE event_id = ? RETURNING receiver`).get(receiver, eventId)?.receiver;
  }

  delivered(eventId) {
    this.db.prepare("DELETE FROM pending WHERE event_id = ?").run(eventId);
  }

  close() {
    this.db.close();
  }
}
