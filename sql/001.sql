CREATE TABLE IF NOT EXISTS sessions (
 id text PRIMARY KEY, created timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS events (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), session_id text NOT NULL REFERENCES sessions ON DELETE CASCADE,
 source text NOT NULL DEFAULT 'store', external_id text NOT NULL, raw bytea NOT NULL,
 mode text NOT NULL, created timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(session_id,source,external_id)
);
CREATE TABLE IF NOT EXISTS deliveries (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), event_id uuid NOT NULL REFERENCES events ON DELETE CASCADE,
 parent uuid REFERENCES deliveries ON DELETE CASCADE, operation text,
 state text NOT NULL DEFAULT 'queued', due timestamptz NOT NULL DEFAULT now(),
 claim uuid, lease timestamptz, created timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(parent,operation)
);
CREATE UNIQUE INDEX IF NOT EXISTS one_initial ON deliveries(event_id) WHERE parent IS NULL;
CREATE INDEX IF NOT EXISTS available ON deliveries(due) WHERE state IN ('queued','retry','running');
CREATE TABLE IF NOT EXISTS attempts (
 delivery_id uuid REFERENCES deliveries ON DELETE CASCADE, n int NOT NULL,
 started timestamptz NOT NULL DEFAULT clock_timestamp(), finished timestamptz,
 outcome text NOT NULL DEFAULT 'in flight', status int, detail text, next_retry timestamptz,
 PRIMARY KEY(delivery_id,n)
);
CREATE TABLE IF NOT EXISTS labels (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), session_id text NOT NULL REFERENCES sessions ON DELETE CASCADE,
 delivery_id uuid NOT NULL REFERENCES deliveries ON DELETE CASCADE, created timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(session_id,delivery_id)
);
CREATE TABLE IF NOT EXISTS acks (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, event_id uuid NOT NULL REFERENCES events ON DELETE CASCADE,
 status int NOT NULL, created timestamptz NOT NULL DEFAULT clock_timestamp()
);
