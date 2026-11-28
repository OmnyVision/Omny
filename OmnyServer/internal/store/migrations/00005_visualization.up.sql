CREATE TABLE dashboards (
    dashboardid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    private integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE widget (
    widgetid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    dashboardid bigint NOT NULL REFERENCES dashboards(dashboardid) ON DELETE CASCADE,
    type text NOT NULL,
    name text NOT NULL DEFAULT '',
    config jsonb NOT NULL DEFAULT '{}'::jsonb
);

CREATE TABLE services (
    serviceid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    parentid bigint REFERENCES services(serviceid) ON DELETE CASCADE,
    algorithm integer NOT NULL DEFAULT 0,
    sortorder integer NOT NULL DEFAULT 0,
    status integer NOT NULL DEFAULT 0,
    tags jsonb NOT NULL DEFAULT '[]'::jsonb
);

CREATE TABLE services_links (
    linkid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    serviceid bigint NOT NULL REFERENCES services(serviceid) ON DELETE CASCADE,
    linked_serviceid bigint NOT NULL REFERENCES services(serviceid) ON DELETE CASCADE
);

CREATE TABLE service_problem (
    service_problemid bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    serviceid bigint NOT NULL REFERENCES services(serviceid) ON DELETE CASCADE,
    eventid bigint NOT NULL,
    severity integer NOT NULL DEFAULT 0,
    clock bigint NOT NULL
);
