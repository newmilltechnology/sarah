DROP TABLE IF EXISTS invoice_lines, quote_lines, invoices, quotes, invoicing_counters;
DROP FUNCTION IF EXISTS invoicing_quote_guard(), invoicing_invoice_guard(), invoicing_quote_lines_guard(), invoicing_invoice_lines_guard();
