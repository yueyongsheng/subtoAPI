-- Reports are encrypted in the private history bucket. Keep only opaque references,
-- encrypted filters and the minimum data needed to validate a grant here.
ALTER TABLE conversation_accounts ADD COLUMN IF NOT EXISTS summary_enabled boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS conversation_reports (
 id uuid PRIMARY KEY,
 user_id bigint NOT NULL REFERENCES conversation_accounts(user_id) ON DELETE CASCADE,
 fingerprint text NOT NULL,
 key_ids bigint[] NOT NULL,
 source_count integer NOT NULL CHECK (source_count > 0),
 thread_count integer NOT NULL,
 model text NOT NULL,
 effort text NOT NULL,
 options bytea NOT NULL,
 state text NOT NULL CHECK (state IN ('running','ready','failed')),
 object_name text,
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 UNIQUE(user_id,fingerprint)
);
CREATE INDEX IF NOT EXISTS conversation_reports_list ON conversation_reports(user_id,created_at DESC);
CREATE INDEX IF NOT EXISTS conversation_reports_expiry ON conversation_reports(expires_at);
CREATE UNIQUE INDEX IF NOT EXISTS conversation_reports_inflight ON conversation_reports(user_id) WHERE state='running';
CREATE TABLE IF NOT EXISTS conversation_report_sources (
 report_id uuid NOT NULL REFERENCES conversation_reports(id) ON DELETE CASCADE,
 position integer NOT NULL,
 turn_id bigint NOT NULL REFERENCES conversation_turns(id) ON DELETE CASCADE,
 prompt_object text NOT NULL,
 reply_object text NOT NULL,
 PRIMARY KEY(report_id,position)
);
CREATE INDEX IF NOT EXISTS conversation_reports_turn ON conversation_report_sources(turn_id);

-- A missing or revised source fails the read-time check immediately. Reuse the
-- existing durable object deletion queue, including for an account erasure.
CREATE OR REPLACE FUNCTION conversation_release_report() RETURNS trigger AS $$
BEGIN
 IF OLD.object_name IS NOT NULL THEN
   UPDATE conversation_objects SET purge_after=now() WHERE object_name=OLD.object_name AND turn_id IS NULL;
 END IF;
 RETURN OLD;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS release_report ON conversation_reports;
CREATE TRIGGER release_report AFTER DELETE ON conversation_reports FOR EACH ROW EXECUTE FUNCTION conversation_release_report();

CREATE OR REPLACE FUNCTION conversation_revoke_reports() RETURNS trigger AS $$
BEGIN
 IF TG_TABLE_NAME='conversation_accounts' THEN
   IF NOT NEW.enabled OR NOT NEW.summary_enabled THEN
     DELETE FROM conversation_reports WHERE user_id=NEW.user_id;
   END IF;
 ELSE
   IF NOT NEW.allowed OR OLD.user_id<>NEW.user_id OR OLD.scope<>NEW.scope OR OLD.retention_days<>NEW.retention_days THEN
     DELETE FROM conversation_reports WHERE user_id=OLD.user_id AND OLD.api_key_id=ANY(key_ids);
   END IF;
 END IF;
 RETURN NEW;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS revoke_account_reports ON conversation_accounts;
CREATE TRIGGER revoke_account_reports AFTER UPDATE OF enabled,summary_enabled ON conversation_accounts FOR EACH ROW EXECUTE FUNCTION conversation_revoke_reports();
DROP TRIGGER IF EXISTS revoke_key_reports ON conversation_keys;
CREATE TRIGGER revoke_key_reports AFTER UPDATE OF allowed,scope,user_id,retention_days ON conversation_keys FOR EACH ROW EXECUTE FUNCTION conversation_revoke_reports();
