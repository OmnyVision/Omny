-- Лизинги worker'ов для шардирования опроса (fencing tokens).
-- Каждый worker владеет шардом hosts по hash(host_id) % worker_count.
CREATE TABLE worker_leases (
    worker_id text PRIMARY KEY,
    fencing_token text NOT NULL,
    expires_at bigint NOT NULL,
    last_heartbeat bigint NOT NULL DEFAULT 0
);
