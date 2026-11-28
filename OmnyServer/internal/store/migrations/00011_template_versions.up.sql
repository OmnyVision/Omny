-- Template versioning and template-level macros.

CREATE TABLE template_versions (
    versionid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    templateid bigint NOT NULL REFERENCES templates(templateid) ON DELETE CASCADE,
    version integer NOT NULL,
    status text NOT NULL DEFAULT 'draft', -- draft | published | archived
    config jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (templateid, version)
);

CREATE TABLE template_macros (
    templatemacroid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    templateid bigint NOT NULL REFERENCES templates(templateid) ON DELETE CASCADE,
    macro text NOT NULL,
    value text NOT NULL DEFAULT '',
    UNIQUE (templateid, macro)
);
