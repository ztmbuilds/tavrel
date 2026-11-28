ALTER TABLE resources ADD COLUMN last_resolved_ns INTEGER NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_spans_resource_id ON spans (resource_id);

CREATE INDEX IF NOT EXISTS idx_logs_resource_id ON logs (resource_id);
