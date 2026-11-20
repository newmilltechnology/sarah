package clearinghouse

import (
	"errors"
	"testing"
)

func TestKindsAndErrorsAreDistinct(t *testing.T) {
	kinds := map[Kind]bool{Kind999: true, Kind277CA: true, Kind835: true}
	if len(kinds) != 3 {
		t.Fatal("kinds repeat")
	}
	if errors.Is(ErrUnknownProvider, ErrInvalidTenant) {
		t.Fatal("errors alias")
	}
}
