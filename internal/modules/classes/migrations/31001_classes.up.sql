-- 31001 classes: group classes, their sessions and their seats.
-- Attendees and guardians are customers, instructors and the staff who
-- book or mark are users, and a level is another module's: all named by
-- id only, with no foreign key outside this module.

CREATE TABLE classes_classes (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 120),
    location text NOT NULL CHECK (char_length(location) <= 120),
    staff_ids uuid[] NOT NULL CHECK (cardinality(staff_ids) <= 4),
    capacity integer NOT NULL CHECK (capacity BETWEEN 1 AND 500),
    per_staff integer NOT NULL CHECK (per_staff BETWEEN 0 AND 100),
    level_ref uuid,
    active boolean NOT NULL,
    version integer NOT NULL CHECK (version >= 1),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    UNIQUE (tenant_id, id)
);

CREATE TABLE classes_sessions (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    class_id uuid NOT NULL,
    starts_at timestamptz NOT NULL,
    minutes integer NOT NULL CHECK (minutes BETWEEN 1 AND 600),
    status text NOT NULL CHECK (status IN ('scheduled', 'cancelled')),
    version integer NOT NULL CHECK (version >= 1),
    synthetic boolean NOT NULL,
    UNIQUE (tenant_id, id),
    FOREIGN KEY (tenant_id, class_id) REFERENCES classes_classes (tenant_id, id)
);

CREATE INDEX classes_sessions_by_time ON classes_sessions (tenant_id, starts_at, id);
CREATE INDEX classes_sessions_by_class ON classes_sessions (tenant_id, class_id, starts_at);

CREATE TABLE classes_seats (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    session_id uuid NOT NULL,
    class_id uuid NOT NULL,
    attendee_ref uuid NOT NULL,
    guardian_ref uuid,
    booked_by uuid,
    status text NOT NULL CHECK (status IN ('booked', 'waitlisted', 'cancelled', 'attended', 'no_show')),
    marked_by uuid,
    version integer NOT NULL CHECK (version >= 1),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    FOREIGN KEY (tenant_id, session_id) REFERENCES classes_sessions (tenant_id, id),
    FOREIGN KEY (tenant_id, class_id) REFERENCES classes_classes (tenant_id, id),
    CHECK (guardian_ref IS NULL OR guardian_ref <> attendee_ref),
    CHECK ((status IN ('attended', 'no_show')) = (marked_by IS NOT NULL))
);

-- An attendee holds at most one seat in a session.
CREATE UNIQUE INDEX classes_seats_one_each ON classes_seats (tenant_id, session_id, attendee_ref) WHERE status <> 'cancelled';
CREATE INDEX classes_seats_by_session ON classes_seats (tenant_id, session_id, created_at, id);
CREATE INDEX classes_seats_by_attendee ON classes_seats (tenant_id, attendee_ref);

ALTER TABLE classes_classes ENABLE ROW LEVEL SECURITY;
ALTER TABLE classes_classes FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON classes_classes FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE classes_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE classes_sessions FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON classes_sessions FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

ALTER TABLE classes_seats ENABLE ROW LEVEL SECURITY;
ALTER TABLE classes_seats FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON classes_seats FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- Nothing is removed: a class is turned off, a session or a seat
-- cancelled.
GRANT SELECT, INSERT, UPDATE ON classes_classes, classes_sessions, classes_seats TO newmill_app;
