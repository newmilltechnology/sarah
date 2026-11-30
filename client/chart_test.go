package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A build without the clinical layer has no clinical part: the client's
// page shows no notes or care team, its actions are not found, and the
// list shows no care-team line. The page still renders.
func TestChartWithoutClinicalPart(t *testing.T) {
	saved, savedPages := chartParts, livePageParts["chart"]
	chartParts, livePageParts["chart"] = nil, nil
	t.Cleanup(func() { chartParts, livePageParts["chart"] = saved, savedPages })

	h, _ := signedIn(t, "clinician")
	rec := send(h, http.MethodGet, "/clients/"+fakeClient, nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "Session notes") || strings.Contains(body, "Care team") {
		t.Fatalf("chart without the clinical part: %d, notes or team shown", rec.Code)
	}
	if !strings.Contains(body, "Appointments") {
		t.Fatal("chart without the clinical part lost the core sections")
	}
	if rec := send(h, http.MethodPost, "/clients/"+fakeClient+"/notes", url.Values{"body": {"SYNTH note"}}); rec.Code != http.StatusNotFound {
		t.Fatalf("note action without the clinical part = %d", rec.Code)
	}
	if rec := send(h, http.MethodGet, "/", nil); strings.Contains(rec.Body.String(), "care-team change") {
		t.Fatal("the list shows a care-team line without the clinical part")
	}
}
