export type ID = string;
export interface StoreEvent {
  id: ID;
  external_id: string;
  mode: "failure" | "restored" | "duplicate" | "lost";
  created: string;
  body: { id: string; type: string; order: string | Record<string, unknown> };
}
export interface Delivery {
  id: ID;
  event_id: ID;
  parent: ID | null;
  state:
    | "queued"
    | "running"
    | "retry"
    | "exhausted"
    | "unknown"
    | "delivered"
    | "permanent";
  created: string;
  due: string | null;
}
export interface Attempt {
  delivery_id: ID;
  n: number;
  started: string;
  finished: string | null;
  outcome: string;
  status: number | null;
  detail: string | null;
  next_retry: string | null;
}
export interface Label {
  id: ID;
  delivery_id: ID;
  created: string;
}
export interface Ack {
  event_id: ID;
  status: string | number;
  created: string;
}
export interface Snapshot {
  events: StoreEvent[];
  deliveries: Delivery[];
  attempts: Attempt[];
  labels: Label[];
  acks: Ack[];
}
