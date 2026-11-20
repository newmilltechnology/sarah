package proppg

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

func TestNewNeedsPoolAndKey(t *testing.T) {
	if _, err := New(nil, make([]byte, 32)); !errors.Is(err, ErrMissingPool) {
		t.Fatalf("nil pool: %v", err)
	}
}

func TestIDsCheckedBeforeTheDatabase(t *testing.T) {
	s := &Store{fieldKey: make([]byte, 32)} // no pool: any database call would panic
	ctx := context.Background()
	const good = "00000000-0000-4000-8000-000000000001"
	checks := map[string]error{}
	_, checks["get property"] = s.GetProperty(ctx, good, "SYNTH-not-a-uuid")
	_, checks["bad tenant"] = s.ListProperties(ctx, "SYNTH-not-a-uuid")
	_, checks["list units"] = s.ListUnits(ctx, good, "x")
	_, checks["get lease"] = s.GetLease(ctx, good, "")
	_, checks["list leases"] = s.ListLeases(ctx, good, "x")
	checks["activate"] = s.ActivateLease(ctx, good, "x")
	_, _, checks["ledger"] = s.Ledger(ctx, good, "x")
	checks["void"] = s.VoidCharge(ctx, good, good, "x", synthNow)
	_, checks["refund"] = s.AddRefund(ctx, propsvc.Refund{TenantID: good, ID: good, PaymentID: good})
	_, _, checks["get document"] = s.GetDocument(ctx, good, "x")
	_, checks["list documents"] = s.ListDocuments(ctx, good, property.OwnerLease, "x")
	for name, err := range checks {
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want ErrInvalid", name, err)
		}
	}
}

func TestDocumentMustMatchItsHash(t *testing.T) {
	s := &Store{fieldKey: make([]byte, 32)}
	content := []byte("SYNTH notice")
	d := synthDocument("00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002",
		"00000000-0000-4000-8000-000000000003", content)
	d.SHA256 = strings.Repeat("0", 64)
	if err := s.InsertDocument(context.Background(), d, content, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("mismatched hash: %v", err)
	}
}

func TestDBErrCarriesNoDetail(t *testing.T) {
	err := final("insert property", errors.New("SYNTH server detail: key (name)=(SYNTH Mill Court)"))
	if strings.Contains(err.Error(), "SYNTH") || err.Error() != "proppg: insert property" {
		t.Fatalf("error text %q", err.Error())
	}
	if final("x", propsvc.ErrConflict) != propsvc.ErrConflict {
		t.Fatal("sentinel not kept")
	}
}

func TestDocumentAAD(t *testing.T) {
	if !bytes.Equal(DocumentAAD("a", "b"), []byte("property_documents.content_enc:a:b")) {
		t.Fatal("aad shape")
	}
}
