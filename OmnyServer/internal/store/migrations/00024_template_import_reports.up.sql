-- Отчёт о совместимости импорта шаблона (XML import).
CREATE TABLE template_import_reports (
    templateid bigint PRIMARY KEY REFERENCES templates(templateid) ON DELETE CASCADE,
    report jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
