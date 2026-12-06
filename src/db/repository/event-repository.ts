import type { DbDriver } from '../driver.js';

export type EventAction =
  | 'capture'
  | 'confirm'
  | 'retract'
  | 'supersede'
  | 'conflict'
  | 'stale'
  | 'resolve'
  | 'edit';

export interface FactEvent {
  readonly id: string;
  readonly factId: string;
  readonly action: EventAction;
  readonly payload: Readonly<Record<string, unknown>>;
  readonly actor: string;
  readonly ts: string;
}

interface EventRow {
  id: string;
  fact_id: string;
  action: string;
  payload: string;
  actor: string;
  ts: string;
}

function toEvent(row: EventRow): FactEvent {
  let payload: Record<string, unknown> = {};
  try {
    const parsed: unknown = JSON.parse(row.payload);
    if (parsed !== null && typeof parsed === 'object') {
      payload = parsed as Record<string, unknown>;
    }
  } catch {
    payload = { parseError: true };
  }
  // action 由 DB 的 CHECK 约束限定在 EventAction 取值内
  return {
    id: row.id,
    factId: row.fact_id,
    action: row.action as EventAction,
    payload,
    actor: row.actor,
    ts: row.ts,
  };
}

export function appendEvent(db: DbDriver, event: FactEvent): void {
  db.execute(
    'INSERT INTO fact_events (id, fact_id, action, payload, actor, ts) VALUES (?, ?, ?, ?, ?, ?)',
    [
      event.id,
      event.factId,
      event.action,
      JSON.stringify(event.payload),
      event.actor,
      event.ts,
    ],
  );
}

export function listEventsByFact(db: DbDriver, factId: string): FactEvent[] {
  return db.query<EventRow>(
    'SELECT id, fact_id, action, payload, actor, ts FROM fact_events WHERE fact_id = ? ORDER BY ts ASC, id ASC',
    [factId],
  ).map(toEvent);
}
