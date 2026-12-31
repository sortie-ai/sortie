package hostaccess

import "testing"

func TestListenAcceptsThisProcessOnDarwin(t *testing.T) {
	t.Parallel()

	testConnectionFromThisProcessArrives(t)
}
