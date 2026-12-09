#!/bin/sh
set -eu
psql --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" -v ON_ERROR_STOP=1 <<'SQL'
\getenv migrator_password LOGS_MIGRATOR_PASSWORD
\getenv reader_password LOGS_READER_PASSWORD
CREATE ROLE logs_migrator LOGIN PASSWORD :'migrator_password';
CREATE ROLE logs_reader LOGIN PASSWORD :'reader_password';
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE, CREATE ON SCHEMA public TO logs_migrator;
GRANT USAGE ON SCHEMA public TO logs_reader;
SQL
