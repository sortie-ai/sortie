package hostaccess

import "testing"

func TestOwnAfterHolderIsKilledOnDarwin(t *testing.T) {
	t.Parallel()

	testOwnAfterHolderIsKilled(t)
}
