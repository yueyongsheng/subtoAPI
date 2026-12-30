-- Recording is independent of history visibility and summary access. No backfill
-- of legacy stops: their actor is unknown. An admin stop is a durable lock.
ALTER TABLE conversation_keys ADD COLUMN IF NOT EXISTS admin_locked boolean NOT NULL DEFAULT false;
ALTER TABLE conversation_keys ADD CONSTRAINT conversation_record_lock CHECK (NOT (admin_locked AND recording));

-- Only switch metadata. Never store prompts, titles, API keys or login tokens.
CREATE TABLE conversation_record_events (
    id bigserial PRIMARY KEY,
    api_key_id bigint NOT NULL REFERENCES conversation_keys(api_key_id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES conversation_accounts(user_id) ON DELETE CASCADE,
    actor_id bigint REFERENCES users(id) ON DELETE SET NULL,
    actor_kind text NOT NULL CHECK (actor_kind IN ('admin','owner')),
    action text NOT NULL CHECK (action IN ('start','close','pause')),
    source text NOT NULL CHECK (source IN ('single','keys','account','platform')),
    generation bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (api_key_id, generation)
);
CREATE INDEX conversation_record_events_owner ON conversation_record_events(user_id,id DESC);
