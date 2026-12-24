ALTER TABLE alerts ADD COLUMN recipient_required boolean NOT NULL DEFAULT false;

UPDATE alerts SET recipient_required = true
WHERE userid IS NOT NULL AND dedupe_key LIKE 'recovery:v2:%';
