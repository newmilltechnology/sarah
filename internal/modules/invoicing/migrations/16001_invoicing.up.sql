-- The invoicing module (API v2, approved by core 2026-11-23): quotes and
-- invoices, their lines, and the per-tenant number counters. Customer,
-- account and booking are held by value, as payments holds them; so are the
-- payments charge an issued invoice posted and the documents record of its
-- PDF. No foreign key crosses into another module.

CREATE TABLE invoicing_counters (
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    series text NOT NULL CHECK (series IN ('quote', 'invoice')),
    last bigint NOT NULL CHECK (last > 0),
    PRIMARY KEY (tenant_id, series)
);

CREATE TABLE quotes (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    number text,
    status text NOT NULL CHECK (status IN ('draft', 'sent', 'accepted', 'declined')),
    customer_ref uuid,
    account_ref uuid,
    booking_ref uuid,
    title text NOT NULL DEFAULT '' CHECK (char_length(title) <= 200),
    notes text NOT NULL DEFAULT '' CHECK (char_length(notes) <= 2000),
    total_cents bigint NOT NULL CHECK (total_cents >= 0),
    currency text NOT NULL CHECK (currency = 'USD'),
    source_type text CHECK (source_type ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)?$' AND char_length(source_type) <= 64),
    source_ref text CHECK (source_ref ~ '^[A-Za-z0-9_-]{1,128}$'),
    sent_on date,
    expires_on date,
    accepted_by uuid REFERENCES users (id),
    accepted_at timestamptz,
    declined_by uuid REFERENCES users (id),
    declined_at timestamptz,
    -- the invoice made from it, once converted (invoices.quote_id is the
    -- other end)
    invoice_id uuid UNIQUE,
    created_by uuid REFERENCES users (id),
    created_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    UNIQUE (tenant_id, number),
    CONSTRAINT quotes_owed_by CHECK (customer_ref IS NOT NULL OR account_ref IS NOT NULL),
    CONSTRAINT quotes_numbered CHECK ((status = 'draft') = (number IS NULL)),
    CONSTRAINT quotes_sent CHECK (status = 'draft' OR (sent_on IS NOT NULL AND expires_on IS NOT NULL)),
    CONSTRAINT quotes_accepted CHECK ((status = 'accepted') = (accepted_at IS NOT NULL AND accepted_by IS NOT NULL)),
    CONSTRAINT quotes_declined CHECK ((status = 'declined') = (declined_at IS NOT NULL AND declined_by IS NOT NULL)),
    CONSTRAINT quotes_converted CHECK (invoice_id IS NULL OR status = 'accepted'),
    CONSTRAINT quotes_source CHECK ((source_type IS NULL) = (source_ref IS NULL))
);

CREATE INDEX quotes_tenant_created_idx ON quotes (tenant_id, created_at DESC, id DESC);
CREATE INDEX quotes_tenant_customer_idx ON quotes (tenant_id, customer_ref) WHERE customer_ref IS NOT NULL;
CREATE INDEX quotes_tenant_account_idx ON quotes (tenant_id, account_ref) WHERE account_ref IS NOT NULL;

CREATE TABLE invoices (
    id uuid PRIMARY KEY,
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    number text,
    status text NOT NULL CHECK (status IN ('draft', 'issuing', 'issued', 'void')),
    customer_ref uuid,
    account_ref uuid,
    booking_ref uuid,
    title text NOT NULL DEFAULT '' CHECK (char_length(title) <= 200),
    notes text NOT NULL DEFAULT '' CHECK (char_length(notes) <= 2000),
    total_cents bigint NOT NULL CHECK (total_cents >= 0),
    currency text NOT NULL CHECK (currency = 'USD'),
    source_type text CHECK (source_type ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)?$' AND char_length(source_type) <= 64),
    source_ref text CHECK (source_ref ~ '^[A-Za-z0-9_-]{1,128}$'),
    quote_id uuid UNIQUE REFERENCES quotes (id),
    issued_on date,
    due_on date,
    -- the payments charge, by value
    charge_id uuid,
    -- the documents record of the newest PDF, by value
    pdf_document_id uuid,
    voided_by uuid REFERENCES users (id),
    voided_at timestamptz,
    void_reason text CHECK (char_length(void_reason) BETWEEN 1 AND 200),
    created_by uuid REFERENCES users (id),
    created_at timestamptz NOT NULL,
    synthetic boolean NOT NULL,
    UNIQUE (tenant_id, number),
    UNIQUE (tenant_id, charge_id),
    CONSTRAINT invoices_owed_by CHECK (customer_ref IS NOT NULL OR account_ref IS NOT NULL),
    CONSTRAINT invoices_numbered CHECK ((status = 'draft') = (number IS NULL)),
    CONSTRAINT invoices_issued CHECK (status = 'draft' OR (issued_on IS NOT NULL AND due_on IS NOT NULL AND charge_id IS NOT NULL AND total_cents > 0)),
    CONSTRAINT invoices_due CHECK (due_on IS NULL OR issued_on IS NULL OR due_on >= issued_on),
    CONSTRAINT invoices_pdf CHECK (pdf_document_id IS NULL OR status IN ('issued', 'void')),
    CONSTRAINT invoices_void CHECK ((status = 'void') = (voided_at IS NOT NULL AND voided_by IS NOT NULL AND void_reason IS NOT NULL)),
    CONSTRAINT invoices_source CHECK ((source_type IS NULL) = (source_ref IS NULL))
);

CREATE INDEX invoices_tenant_created_idx ON invoices (tenant_id, created_at DESC, id DESC);
CREATE INDEX invoices_tenant_customer_idx ON invoices (tenant_id, customer_ref) WHERE customer_ref IS NOT NULL;
CREATE INDEX invoices_tenant_account_idx ON invoices (tenant_id, account_ref) WHERE account_ref IS NOT NULL;

CREATE TABLE quote_lines (
    quote_id uuid NOT NULL REFERENCES quotes (id),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    position int NOT NULL CHECK (position BETWEEN 0 AND 99),
    description text NOT NULL CHECK (char_length(description) BETWEEN 1 AND 200),
    quantity_milli bigint NOT NULL CHECK (quantity_milli > 0 AND quantity_milli <= 1000000000),
    unit_price_cents bigint NOT NULL CHECK (unit_price_cents >= 0 AND unit_price_cents <= 100000000),
    amount_cents bigint NOT NULL CHECK (amount_cents >= 0),
    synthetic boolean NOT NULL,
    PRIMARY KEY (quote_id, position)
);

CREATE TABLE invoice_lines (
    invoice_id uuid NOT NULL REFERENCES invoices (id),
    tenant_id uuid NOT NULL REFERENCES tenants (id),
    position int NOT NULL CHECK (position BETWEEN 0 AND 99),
    description text NOT NULL CHECK (char_length(description) BETWEEN 1 AND 200),
    quantity_milli bigint NOT NULL CHECK (quantity_milli > 0 AND quantity_milli <= 1000000000),
    unit_price_cents bigint NOT NULL CHECK (unit_price_cents >= 0 AND unit_price_cents <= 100000000),
    amount_cents bigint NOT NULL CHECK (amount_cents >= 0),
    synthetic boolean NOT NULL,
    PRIMARY KEY (invoice_id, position)
);

-- Only a draft changes. A quote moves draft -> sent -> accepted or declined,
-- and an accepted quote gets its invoice once; once sent, its content never
-- changes.
CREATE OR REPLACE FUNCTION invoicing_quote_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status <> 'draft' AND (NEW.number, NEW.customer_ref, NEW.account_ref, NEW.booking_ref, NEW.title, NEW.notes,
            NEW.total_cents, NEW.currency, NEW.source_type, NEW.source_ref, NEW.sent_on, NEW.expires_on, NEW.tenant_id,
            NEW.created_by, NEW.created_at, NEW.synthetic)
        IS DISTINCT FROM (OLD.number, OLD.customer_ref, OLD.account_ref, OLD.booking_ref, OLD.title, OLD.notes,
            OLD.total_cents, OLD.currency, OLD.source_type, OLD.source_ref, OLD.sent_on, OLD.expires_on, OLD.tenant_id,
            OLD.created_by, OLD.created_at, OLD.synthetic) THEN
        RAISE EXCEPTION 'invoicing: quote is not a draft' USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.status <> OLD.status AND NOT (
            (OLD.status = 'draft' AND NEW.status = 'sent') OR
            (OLD.status = 'sent' AND NEW.status IN ('accepted', 'declined'))) THEN
        RAISE EXCEPTION 'invoicing: quote status move not allowed' USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.invoice_id IS NOT NULL AND NEW.invoice_id IS DISTINCT FROM OLD.invoice_id THEN
        RAISE EXCEPTION 'invoicing: quote already converted' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER quotes_guard BEFORE UPDATE ON quotes FOR EACH ROW EXECUTE FUNCTION invoicing_quote_guard();

-- An invoice moves draft -> issuing -> issued -> void. Once it leaves
-- draft, its content, number and dates never change; only its PDF and its
-- void fields are set later.
CREATE OR REPLACE FUNCTION invoicing_invoice_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status <> 'draft' AND (NEW.number, NEW.customer_ref, NEW.account_ref, NEW.booking_ref, NEW.title, NEW.notes,
            NEW.total_cents, NEW.currency, NEW.source_type, NEW.source_ref, NEW.quote_id, NEW.issued_on, NEW.due_on,
            NEW.charge_id, NEW.tenant_id, NEW.created_by, NEW.created_at, NEW.synthetic)
        IS DISTINCT FROM (OLD.number, OLD.customer_ref, OLD.account_ref, OLD.booking_ref, OLD.title, OLD.notes,
            OLD.total_cents, OLD.currency, OLD.source_type, OLD.source_ref, OLD.quote_id, OLD.issued_on, OLD.due_on,
            OLD.charge_id, OLD.tenant_id, OLD.created_by, OLD.created_at, OLD.synthetic) THEN
        RAISE EXCEPTION 'invoicing: invoice is not a draft' USING ERRCODE = 'check_violation';
    END IF;
    IF NEW.status <> OLD.status AND NOT (
            (OLD.status = 'draft' AND NEW.status = 'issuing') OR
            (OLD.status = 'issuing' AND NEW.status = 'issued') OR
            (OLD.status = 'issued' AND NEW.status = 'void')) THEN
        RAISE EXCEPTION 'invoicing: invoice status move not allowed' USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.status = 'void' AND NEW.pdf_document_id IS DISTINCT FROM OLD.pdf_document_id THEN
        RAISE EXCEPTION 'invoicing: invoice is void' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER invoices_guard BEFORE UPDATE ON invoices FOR EACH ROW EXECUTE FUNCTION invoicing_invoice_guard();

-- Lines change only while their quote or invoice is a draft. (Two
-- functions: plpgsql resolves NEW.<column> at run time, so one function
-- cannot name both parent columns.)
CREATE OR REPLACE FUNCTION invoicing_quote_lines_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (SELECT status FROM quotes WHERE id = CASE WHEN TG_OP = 'DELETE' THEN OLD.quote_id ELSE NEW.quote_id END)
            IS DISTINCT FROM 'draft' THEN
        RAISE EXCEPTION 'invoicing: lines of a sent quote' USING ERRCODE = 'check_violation';
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION invoicing_invoice_lines_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (SELECT status FROM invoices WHERE id = CASE WHEN TG_OP = 'DELETE' THEN OLD.invoice_id ELSE NEW.invoice_id END)
            IS DISTINCT FROM 'draft' THEN
        RAISE EXCEPTION 'invoicing: lines of an issued invoice' USING ERRCODE = 'check_violation';
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER quote_lines_guard BEFORE INSERT OR UPDATE OR DELETE ON quote_lines
    FOR EACH ROW EXECUTE FUNCTION invoicing_quote_lines_guard();
CREATE TRIGGER invoice_lines_guard BEFORE INSERT OR UPDATE OR DELETE ON invoice_lines
    FOR EACH ROW EXECUTE FUNCTION invoicing_invoice_lines_guard();

ALTER TABLE invoicing_counters ENABLE ROW LEVEL SECURITY;
ALTER TABLE invoicing_counters FORCE ROW LEVEL SECURITY;
ALTER TABLE quotes ENABLE ROW LEVEL SECURITY;
ALTER TABLE quotes FORCE ROW LEVEL SECURITY;
ALTER TABLE invoices ENABLE ROW LEVEL SECURITY;
ALTER TABLE invoices FORCE ROW LEVEL SECURITY;
ALTER TABLE quote_lines ENABLE ROW LEVEL SECURITY;
ALTER TABLE quote_lines FORCE ROW LEVEL SECURITY;
ALTER TABLE invoice_lines ENABLE ROW LEVEL SECURITY;
ALTER TABLE invoice_lines FORCE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON invoicing_counters FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);
CREATE POLICY tenant_isolation ON quotes FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);
CREATE POLICY tenant_isolation ON invoices FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);
CREATE POLICY tenant_isolation ON quote_lines FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);
CREATE POLICY tenant_isolation ON invoice_lines FOR ALL
    USING (tenant_id = current_setting('app.tenant_id')::uuid)
    WITH CHECK (tenant_id = current_setting('app.tenant_id')::uuid);

-- No DELETE of a quote, an invoice or a counter. A draft's lines are
-- replaced by delete and insert; the guard refuses it once sent or issued.
GRANT SELECT, INSERT, UPDATE ON invoicing_counters, quotes, invoices TO newmill_app;
GRANT SELECT, INSERT, DELETE ON quote_lines, invoice_lines TO newmill_app;
