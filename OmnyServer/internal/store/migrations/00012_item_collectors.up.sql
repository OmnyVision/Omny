-- Item type expansion: collector parameters (params already exists from 00001).

ALTER TABLE items ADD COLUMN headers jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE items ADD COLUMN auth_ref text NOT NULL DEFAULT '';
ALTER TABLE items ADD COLUMN timeout integer NOT NULL DEFAULT 0;
ALTER TABLE items ADD COLUMN retries integer NOT NULL DEFAULT 0;
ALTER TABLE items ADD COLUMN proxy_id bigint REFERENCES hosts(hostid) ON DELETE SET NULL;
ALTER TABLE items ADD COLUMN security_profile_id bigint;
