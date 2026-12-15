package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDPAPICacheRoundTripWithoutPlaintext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	manager := newAuthManager()
	manager.cachePath = path
	manager.pollInterval = 10
	original := &credentials{
		CookieHeader:       "Authorization=secret-cookie-value",
		WorkspaceID:        "workspace-test",
		ModelID:            defaultModelID,
		ExpiresAt:          4102444800,
		AuthorizedAt:       4102440000,
		AccountFingerprint: "fingerprint",
	}
	if err := manager.saveCache(original); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret-cookie-value") {
		t.Fatal("credential cache contains plaintext cookie")
	}
	loaded, err := manager.loadCache()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.CookieHeader != original.CookieHeader || loaded.WorkspaceID != original.WorkspaceID || loaded.ModelID != original.ModelID {
		t.Fatalf("cache round-trip mismatch: %#v", loaded)
	}
}

func TestExpiredCookieDetection(t *testing.T) {
	manager := newAuthManager()
	future := &credentials{CookieHeader: "Authorization=x", ExpiresAt: float64(4102444800)}
	if !manager.cookieStillUnexpired(future) {
		t.Fatal("future cookie should be accepted")
	}
	past := &credentials{CookieHeader: "Authorization=x", ExpiresAt: 1}
	if manager.cookieStillUnexpired(past) {
		t.Fatal("expired cookie should be rejected")
	}
}
