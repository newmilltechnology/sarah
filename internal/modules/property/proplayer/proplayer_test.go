package proplayer

import (
	"testing"

	"newmill-platform/internal/modules/customers/custapi"
)

type fakeRegistry struct{ words custapi.Words }

func (f *fakeRegistry) SetWords(w custapi.Words) error { f.words = w; return nil }

func TestRegisterGivesTheWords(t *testing.T) {
	var f fakeRegistry
	if err := Register(&f); err != nil || f.words.One != "resident" || f.words.Many != "residents" {
		t.Fatalf("Register = %v, words %+v", err, f.words)
	}
	if Register(nil) == nil {
		t.Fatal("a nil registry accepted")
	}
}
