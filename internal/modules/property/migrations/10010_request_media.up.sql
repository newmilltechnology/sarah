-- Request media: before and after photos and short videos of a repair.
-- The bytes live in the core's sealed uploads; a row here is made first,
-- with the phone's location as the phone gave it, and is attached when the
-- upload finishes, with the server's receive time and the file's SHA-256.
-- P1: a photo can show a resident's home.
ALTER TABLE property_requests ADD CONSTRAINT property_requests_tenant_id_id_key UNIQUE (tenant_id, id);

CREATE TABLE property_request_media (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    request_id uuid NOT NULL,
    media text NOT NULL CHECK (media IN ('photo', 'video')),
    phase text NOT NULL CHECK (phase IN ('before', 'after', 'other')),
    latitude double precision CHECK (latitude BETWEEN -90 AND 90),
    longitude double precision CHECK (longitude BETWEEN -180 AND 180),
    accuracy_m double precision CHECK (accuracy_m >= 0 AND accuracy_m <= 100000),
    upload_id uuid,
    sha256 text CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size_bytes bigint CHECK (size_bytes > 0),
    content_type text,
    received_at timestamptz,
    created_by uuid NOT NULL REFERENCES users (id),
    synthetic boolean NOT NULL CHECK (synthetic),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((latitude IS NULL) = (longitude IS NULL)),
    CHECK ((upload_id IS NULL) = (received_at IS NULL)
        AND (upload_id IS NULL) = (sha256 IS NULL)
        AND (upload_id IS NULL) = (size_bytes IS NULL)
        AND (upload_id IS NULL) = (content_type IS NULL)),
    FOREIGN KEY (tenant_id, request_id) REFERENCES property_requests (tenant_id, id)
);

CREATE INDEX property_request_media_request_idx ON property_request_media (tenant_id, request_id, created_at);
CREATE UNIQUE INDEX property_request_media_upload_idx ON property_request_media (upload_id) WHERE upload_id IS NOT NULL;

ALTER TABLE property_request_media ENABLE ROW LEVEL SECURITY;
ALTER TABLE property_request_media FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON property_request_media FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

GRANT SELECT, INSERT, UPDATE ON property_request_media TO newmill_app;
