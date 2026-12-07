package recordkit

import (
	"errors"
	"strconv"
	"strings"
)

// TableName is the name of a module's table: "<module>_records".
func TableName(module string) string { return module + "_records" }

// TableSQL is the up migration that makes a module's record table: one
// row per record, the kind's plain columns, the rest sealed in fields_enc.
// Row level security keeps each business to its own rows; the app may
// read, insert and update the changing columns, and never delete. Parent
// is a record of the same table; references to other modules' records are
// ids only, with no foreign key. version is the module's first migration
// version, named in the file's comment.
func TableSQL(module string, version int) string {
	t := TableName(module)
	return `-- ` + strconv.Itoa(version) + ` ` + module + `: the module's records (internal/recordkit). Every
-- field but the date, end date, whole number and reference is sealed in
-- fields_enc. Nothing is deleted.

CREATE TABLE ` + t + ` (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    kind text NOT NULL CHECK (kind ~ '^[a-z][a-z0-9]{1,30}$'),
    parent_id uuid REFERENCES ` + t + ` (id),
    ref_type text NOT NULL DEFAULT '' CHECK (char_length(ref_type) <= 64),
    ref_id uuid,
    status text NOT NULL CHECK (status ~ '^[a-z][a-z0-9_]{0,30}$'),
    day date,
    day_end date,
    qty bigint NOT NULL DEFAULT 0,
    fields_enc bytea NOT NULL,
    version integer NOT NULL CHECK (version >= 1),
    created_by uuid NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    CHECK ((ref_type = '') = (ref_id IS NULL)),
    CHECK (day_end IS NULL OR (day IS NOT NULL AND day_end >= day))
);

CREATE INDEX ` + t + `_by_kind ON ` + t + ` (tenant_id, kind, parent_id, day);
CREATE INDEX ` + t + `_by_ref ON ` + t + ` (tenant_id, ref_type, ref_id);

ALTER TABLE ` + t + ` ENABLE ROW LEVEL SECURITY;
ALTER TABLE ` + t + ` FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON ` + t + ` FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- No delete: a record is moved to a closing status instead.
GRANT SELECT, INSERT ON ` + t + ` TO newmill_app;
GRANT UPDATE (ref_type, ref_id, status, day, day_end, qty, fields_enc, version, updated_at) ON ` + t + ` TO newmill_app;
`
}

// DownSQL is the down migration of TableSQL.
func DownSQL(module string) string { return "DROP TABLE " + TableName(module) + ";\n" }

// ErrMigration is a module migration that is not the kit's table.
var ErrMigration = errors.New("recordkit: migration is not the kit's table")

// CheckMigration reports whether a module's up and down migrations are
// TableSQL and DownSQL, line endings aside, so every kit module's table has
// the same columns, row security and grants.
func CheckMigration(module string, version int, up, down string) error {
	norm := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	if norm(up) != TableSQL(module, version) || norm(down) != DownSQL(module) {
		return ErrMigration
	}
	return nil
}
