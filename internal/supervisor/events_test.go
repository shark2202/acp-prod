package supervisor

import (
	"errors"
	"testing"
)

func TestCodeOfErrorProviderFailure(t *testing.T) {
	if got := codeOfError(&rpcError{Code: -32603, Message: "Provider request failed"}); got != "provider_error" {
		t.Fatalf("provider error code = %q, want provider_error", got)
	}
	if got := codeOfError(errors.New("transport")); got != "internal_error" {
		t.Fatalf("plain error code = %q, want internal_error", got)
	}
}
