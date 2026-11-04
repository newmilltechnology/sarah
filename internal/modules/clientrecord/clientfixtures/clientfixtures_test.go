package clientfixtures

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

var phoneRe = regexp.MustCompile(`^\+1-555-555-01[0-9]{2}$`)

// checkRecord asserts every rule of the work order on one record.
func checkRecord(t *testing.T, rec Record) {
	t.Helper()

	_, family, found := strings.Cut(rec.LegalName, " ")
	if !found || !strings.HasPrefix(family, "SYNTH") {
		t.Errorf("LegalName %q: family name does not start with SYNTH", rec.LegalName)
	}
	if !phoneRe.MatchString(rec.Phone) {
		t.Errorf("Phone %q does not match +1-555-555-01NN", rec.Phone)
	}
	if !strings.HasSuffix(rec.Email, "@example.com") {
		t.Errorf("Email %q does not end with @example.com", rec.Email)
	}
	if !strings.Contains(rec.AddressLine1, " SYNTH ") || !strings.HasSuffix(rec.AddressLine1, " Street") {
		t.Errorf("AddressLine1 %q is not \"<number> SYNTH <word> Street\"", rec.AddressLine1)
	}
	if !rec.Synthetic {
		t.Error("Synthetic is false")
	}
	if rec.DateOfBirth.IsZero() {
		t.Error("DateOfBirth is zero")
	}
	if !uuidRe.MatchString(rec.ID) {
		t.Errorf("ID %q is not a UUID version 4 string", rec.ID)
	}
	empty := map[string]string{
		"ID":            rec.ID,
		"TenantID":      rec.TenantID,
		"LegalName":     rec.LegalName,
		"PreferredName": rec.PreferredName,
		"Phone":         rec.Phone,
		"Email":         rec.Email,
		"AddressLine1":  rec.AddressLine1,
		"City":          rec.City,
		"Region":        rec.Region,
		"Status":        rec.Status,
	}
	for field, value := range empty {
		if value == "" {
			t.Errorf("field %s is empty", field)
		}
	}
}

func TestGeneratedRecordsPassChecker(t *testing.T) {
	recs := Generate(20261102, 500, "SYNTH-TENANT-ALPHA")
	if len(recs) != 500 {
		t.Fatalf("Generate returned %d records, want 500", len(recs))
	}
	for i, rec := range recs {
		checkRecord(t, rec)
		if rec.City != "SYNTH City" || rec.Region != "SYNTH" {
			t.Errorf("record %d: City/Region = %q/%q, want SYNTH City/SYNTH", i, rec.City, rec.Region)
		}
	}
}

func TestStatusCycles(t *testing.T) {
	want := []string{"active", "discharged", "archived"}
	recs := Generate(7, 12, "SYNTH-TENANT-B")
	for i, rec := range recs {
		if rec.Status != want[i%len(want)] {
			t.Errorf("record %d Status = %q, want %q", i, rec.Status, want[i%len(want)])
		}
	}
}

func TestSameSeedGivesSameRecords(t *testing.T) {
	a := Generate(99, 50, "SYNTH-TENANT-C")
	b := Generate(99, 50, "SYNTH-TENANT-C")
	if len(a) != len(b) {
		t.Fatalf("lengths differ: %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Errorf("record %d differs between runs with the same seed", i)
		}
	}
}

func TestGenerateEmptyTenantIDReturnsNil(t *testing.T) {
	if recs := Generate(20261103, 5, ""); recs != nil {
		t.Errorf("Generate with empty tenantID returned %d records, want nil", len(recs))
	}
	if recs := Generate(20261103, 0, ""); recs != nil {
		t.Errorf("Generate with empty tenantID and n = 0 returned %d records, want nil", len(recs))
	}
}

func TestWriteJSONFirstLineIsHeader(t *testing.T) {
	recs := Generate(5, 3, "SYNTH-TENANT-D")
	var buf bytes.Buffer
	if err := WriteJSON(&buf, recs); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	out := buf.String()
	line, rest, found := strings.Cut(out, "\n")
	if !found {
		t.Fatalf("output has no newline: %q", out)
	}
	if line != HeaderLine {
		t.Errorf("first line = %q, want %q", line, HeaderLine)
	}
	var decoded []Record
	if err := json.Unmarshal([]byte(rest), &decoded); err != nil {
		t.Fatalf("rest of output is not valid JSON: %v", err)
	}
	if len(decoded) != len(recs) {
		t.Errorf("decoded %d records, want %d", len(decoded), len(recs))
	}
}
