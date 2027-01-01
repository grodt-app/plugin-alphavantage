package main

import (
	"testing"

	"github.com/grodt-app/grodt/sdk"
)

// TestEveryManifestHandlerIsRegistered is the check the core runs at start: the manifest names no handler the plugin
// does not register.
func TestEveryManifestHandlerIsRegistered(t *testing.T) {
	if err := sdk.Run(register, nil).CheckManifest("."); err != nil {
		t.Fatal(err)
	}
}
