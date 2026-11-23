package messaging_test

import (
	"testing"

	"newmill-platform/internal/modules/messaging"
	"newmill-platform/internal/modules/messaging/storetest"
)

func TestMemoryStoreContract(t *testing.T) {
	storetest.Run(t, messaging.NewMemoryStore(), id(t), id(t))
}
