-- Opt-in text history. No conversation bodies, provider secrets or user API keys here.
CREATE TABLE IF NOT EXISTS conversation_accounts (
    user_id bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    enabled boolean NOT NULL DEFAULT false,
    quota_mib integer NOT NULL DEFAULT 2048 CHECK (quota_mib BETWEEN 1 AND 1048576),
    warn_percent integer NOT NULL DEFAULT 70 CHECK (warn_percent BETWEEN 1 AND 99),
    revision bigint NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS conversation_keys (
    api_key_id bigint PRIMARY KEY REFERENCES api_keys(id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES conversation_accounts(user_id) ON DELETE CASCADE,
    allowed boolean NOT NULL DEFAULT false,
    recording boolean NOT NULL DEFAULT false,
    used_bytes bigint NOT NULL DEFAULT 0 CHECK (used_bytes >= 0),
    viewer_id bigint REFERENCES users(id) ON DELETE SET NULL,
    quota_mib integer NOT NULL DEFAULT 512 CHECK (quota_mib BETWEEN 1 AND 1048576),
    retention_days integer NOT NULL DEFAULT 7 CHECK (retention_days IN (7,15,30)),
    generation bigint NOT NULL DEFAULT 1,
    consent_at timestamptz,
    consent_version text,
    -- Rotated on reassignment. A newly assigned viewer never gets older threads.
    scope bigint NOT NULL DEFAULT 1,
    CHECK (NOT recording OR (allowed AND consent_at IS NOT NULL AND consent_version IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS conversation_keys_owner ON conversation_keys(user_id);
CREATE INDEX IF NOT EXISTS conversation_keys_viewer ON conversation_keys(viewer_id) WHERE viewer_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS conversation_turns (
    id bigserial PRIMARY KEY,
    api_key_id bigint NOT NULL REFERENCES conversation_keys(api_key_id) ON DELETE CASCADE,
    scope bigint NOT NULL,
    thread_id varchar(64) NOT NULL,
    match_id varchar(64) NOT NULL,
    prompt_object text NOT NULL,
    reply_object text,
    title bytea NOT NULL,
    custom_title bytea,
    status text NOT NULL,
    ungrouped boolean NOT NULL,
    size_bytes bigint NOT NULL,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS conversation_turns_recent ON conversation_turns(api_key_id,scope,thread_id,created_at DESC);
CREATE INDEX IF NOT EXISTS conversation_turns_key_time ON conversation_turns(api_key_id,created_at);
CREATE INDEX IF NOT EXISTS conversation_turns_expiry ON conversation_turns(expires_at);
CREATE TABLE IF NOT EXISTS conversation_requests (
    api_key_id bigint NOT NULL,
    request_id text NOT NULL,
    turn_id bigint NOT NULL REFERENCES conversation_turns(id) ON DELETE CASCADE,
    response_ref varchar(64),
    PRIMARY KEY (api_key_id,request_id)
);
CREATE INDEX IF NOT EXISTS conversation_requests_turn ON conversation_requests(turn_id);
CREATE INDEX IF NOT EXISTS conversation_requests_response ON conversation_requests(api_key_id,response_ref) WHERE response_ref IS NOT NULL;
-- Durable deletion queue also covers interrupted uploads, hard deletes and expired grants.
CREATE TABLE IF NOT EXISTS conversation_objects (
    object_name text PRIMARY KEY,
    turn_id bigint REFERENCES conversation_turns(id) ON DELETE SET NULL,
    purge_after timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS conversation_objects_purge ON conversation_objects(purge_after) WHERE turn_id IS NULL;
CREATE INDEX IF NOT EXISTS conversation_objects_turn ON conversation_objects(turn_id);

-- Non-reversible message references fence delayed retries after explicit deletion.
CREATE INDEX IF NOT EXISTS conversation_turns_match ON conversation_turns(api_key_id,match_id);
CREATE TABLE IF NOT EXISTS conversation_deleted_messages (
    api_key_id bigint NOT NULL REFERENCES conversation_keys(api_key_id) ON DELETE CASCADE,
    match_id varchar(64) NOT NULL,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (api_key_id,match_id)
);
CREATE INDEX IF NOT EXISTS conversation_deleted_expiry ON conversation_deleted_messages(expires_at);

-- Avoid scanning all retained turns twice on every request. An account row lock
-- serializes quota admission, while expiry and deletion release space atomically.
CREATE OR REPLACE FUNCTION conversation_adjust_usage() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        UPDATE conversation_keys SET used_bytes=used_bytes-OLD.size_bytes WHERE api_key_id=OLD.api_key_id;
    ELSIF TG_OP = 'INSERT' THEN
        UPDATE conversation_keys SET used_bytes=used_bytes+NEW.size_bytes WHERE api_key_id=NEW.api_key_id;
    ELSE
        UPDATE conversation_keys SET used_bytes=used_bytes+NEW.size_bytes-OLD.size_bytes WHERE api_key_id=NEW.api_key_id;
    END IF;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS conversation_quota_usage ON conversation_turns;
CREATE TRIGGER conversation_quota_usage AFTER INSERT OR UPDATE OF size_bytes OR DELETE
    ON conversation_turns FOR EACH ROW EXECUTE FUNCTION conversation_adjust_usage();
