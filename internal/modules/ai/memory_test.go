package ai_test

import (
	"testing"

	"newmill-platform/internal/modules/ai"
	"newmill-platform/internal/modules/ai/storetest"
)

func TestMemoryStoreContract(t *testing.T) {
	storetest.Run(t, ai.NewMemoryStore(), "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222")
}
