-- Reports / deliverables: Markdown documents published by agents or imported from
-- the workspace, shown directly in the GUI's Reports page. The idempotent schema.sql
-- supplies the same DDL for fresh installs; this migration brings existing installs
-- up to the same version and records it in schema_migrations.
--
-- task_id / conversation_id deliberately have NO foreign keys: a deliverable is
-- operator-facing history and must survive the deletion of the task or chat that
-- produced it (same convention as findings and the skill/tool usage ledgers).
CREATE TABLE IF NOT EXISTS reports (
    id              BIGSERIAL PRIMARY KEY,
    title           TEXT NOT NULL,
    kind            TEXT NOT NULL DEFAULT 'general',
    target          TEXT NOT NULL DEFAULT '',
    summary         TEXT NOT NULL DEFAULT '',
    content         TEXT NOT NULL DEFAULT '',
    file_path       TEXT NOT NULL DEFAULT '',
    source_path     TEXT NOT NULL DEFAULT '',
    task_id         BIGINT,
    conversation_id BIGINT,
    agent_key       TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_reports_created       ON reports(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_reports_kind          ON reports(kind, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_reports_task          ON reports(task_id) WHERE task_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_reports_conversation  ON reports(conversation_id) WHERE conversation_id IS NOT NULL;
DROP TRIGGER IF EXISTS trg_reports_upd ON reports;
CREATE TRIGGER trg_reports_upd BEFORE UPDATE ON reports
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
