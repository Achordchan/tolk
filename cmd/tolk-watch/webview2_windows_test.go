package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A Microsoft-signed system file passes; a copy of an unsigned file does not.
func TestSignedByMicrosoft(t *testing.T) {
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if err := signedByMicrosoft(ps); err != nil {
		t.Fatalf("%s: %v", ps, err)
	}
	fake := filepath.Join(t.TempDir(), "MicrosoftEdgeWebview2Setup.exe")
	if err := os.WriteFile(fake, []byte("MZ not signed"), 0o700); err != nil {
		t.Fatal(err)
	}
	if signedByMicrosoft(fake) == nil {
		t.Fatal("unsigned file accepted")
	}
}

// A TOLK_VERIFY_FILE already in the environment (the installer sets one)
// does not stand in for the file being checked.
func TestSignedByMicrosoftIgnoresInheritedPath(t *testing.T) {
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	t.Setenv("TOLK_VERIFY_FILE", ps)
	fake := filepath.Join(t.TempDir(), "MicrosoftEdgeWebview2Setup.exe")
	if err := os.WriteFile(fake, []byte("MZ not signed"), 0o700); err != nil {
		t.Fatal(err)
	}
	if signedByMicrosoft(fake) == nil {
		t.Fatal("unsigned file accepted through an inherited TOLK_VERIFY_FILE")
	}
}
