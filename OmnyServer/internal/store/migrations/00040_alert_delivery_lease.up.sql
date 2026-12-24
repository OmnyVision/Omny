ALTER TABLE alerts
    ADD COLUMN delivery_generation bigint NOT NULL DEFAULT 0 CHECK (delivery_generation >= 0),
    ADD COLUMN delivery_lease_until timestamptz,
    ADD CONSTRAINT alert_pending_lease CHECK (delivery_lease_until IS NULL OR status = 0);

ALTER TABLE alert_deliveries ADD COLUMN delivery_generation bigint;
CREATE UNIQUE INDEX alert_delivery_generation ON alert_deliveries (alertid, delivery_generation)
    WHERE delivery_generation IS NOT NULL;
