CREATE TABLE import_destination (
    singleton boolean PRIMARY KEY CHECK (singleton),
    id uuid NOT NULL DEFAULT gen_random_uuid()
);
INSERT INTO import_destination (singleton) VALUES (true);
