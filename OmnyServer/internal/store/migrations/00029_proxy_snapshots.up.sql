CREATE TABLE proxy_snapshots (
    proxy_id bigint NOT NULL,
    config_id text NOT NULL,
    body bytea NOT NULL,
    PRIMARY KEY (proxy_id, config_id)
);
