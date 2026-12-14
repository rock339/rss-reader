package server

import (
	"io"
	"testing"
)

// closeBody closes an HTTP response body used by a test and fails the test if
// the close itself errors. Production handlers still treat close errors on
// already-consumed bodies as non-actionable, but tests should surface them.
func closeBody(t *testing.T, closer io.Closer) {
	t.Helper()
	if err := closer.Close(); err != nil {
		t.Errorf("close response body: %v", err)
	}
}
