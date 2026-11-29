package auth

import "testing"

// The seeded values come from the reference implementation: `uuid(...args)` for the
// e8f4aed5 website with the fixed test secret, and the visit id derived from
// the 2026-11-28 01:23:55 UTC event minute.
func TestDeterministicUUIDMatchesReference(t *testing.T) {
	s := NewTokenSecret("phase0-reference-secret-0123456789")
	salt := HashHex("Sun, 01 Nov 2026 00:00:00 GMT")
	got := s.DeterministicUUID("e8f4aed5-f4bf-4e08-9ce7-388b234d6865", "127.0.0.1",
		"DifferentialTestAgent/1.0", salt)
	if got != "5fc2bdee-e23c-5837-a83c-4ade3e138941" {
		t.Fatalf("session id mismatch: %s", got)
	}
	visitSalt := HashHex("Sat, 28 Nov 2026 01:00:00 GMT")
	if v := s.DeterministicUUID(got, visitSalt); v != "d6a6e8ef-7db3-5f63-9b4f-63ff3cb167d6" {
		t.Fatalf("visit id mismatch: %s", v)
	}
}

// A secure token must round-trip through the AES-GCM wrapper.
func TestSecureTokenRoundTrip(t *testing.T) {
	s := NewTokenSecret("unit-test-secret")
	claims := map[string]any{"userId": "u1", "role": "admin"}
	token, err := s.CreateSecureToken(claims)
	if err != nil {
		t.Fatal(err)
	}
	parsed, ok := s.ParseSecureToken(token)
	if !ok || parsed["userId"] != "u1" {
		t.Fatalf("round trip failed: %v", parsed)
	}
	if _, ok := s.ParseSecureToken("not-a-token"); ok {
		t.Fatal("garbage token accepted")
	}
}

func TestCheckPassword(t *testing.T) {
	if !CheckPassword("umami", SystemPassword) {
		t.Fatal("seed admin hash rejected")
	}
	if CheckPassword("wrong", SystemPassword) {
		t.Fatal("wrong password accepted")
	}
}

func TestAPIKeyShape(t *testing.T) {
	key := GenerateAPIKey()
	if !IsAPIKey(key) || len(key) != 6+32 {
		t.Fatalf("unexpected key shape: %s", key)
	}
	if pref := APIKeyPrefixOf(key); len(pref) != 14 {
		t.Fatalf("unexpected prefix: %s", pref)
	}
	if !IsAPIKeyBlockedPath("/api/admin/users", "") {
		t.Fatal("admin path should block API keys")
	}
	if !IsAPIKeyBlockedPath("/teams/abc/api/admin/users", "") {
		t.Fatal("team rewrite should be undone before the blocked-path check")
	}
	if IsAPIKeyBlockedPath("/api/websites", "") {
		t.Fatal("websites must stay reachable with an API key")
	}
}
