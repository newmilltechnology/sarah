package storetest

import (
	"testing"

	"newmill-platform/internal/modules/claims/claimfixtures"
	"newmill-platform/internal/modules/claims/claimstore"
)

func TestMemoryStoreMeetsTheContract(t *testing.T) {
	Run(t, claimstore.NewMemoryStore(), claimfixtures.TenantID, claimfixtures.OtherTenant)
}
