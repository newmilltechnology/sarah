DROP INDEX care_team_by_clinician;
DROP INDEX care_team_one_active;
ALTER TABLE care_team DROP CONSTRAINT care_team_ended_after_start;
ALTER TABLE care_team DROP COLUMN ended_at;
ALTER TABLE care_team DROP COLUMN started_at;
ALTER TABLE care_team DROP COLUMN id;
ALTER TABLE care_team ALTER COLUMN client_ref TYPE text USING client_ref::text;
