package apis_test

import (
	"fmt"
	"net/http"
	"testing"
)

// The guesses at the second step of a sign-in are counted per account, whatever
// address or sign-in attempt they come from; right codes do not count.
func TestTOTPSignInBudgetIsPerAccount(t *testing.T) {
	t.Parallel()

	env := newCeremonyEnv(t)
	bearer := totpBearer(t, env, "users", ceremonyIdentity)
	secret, backup := totpEnroll(t, env, "users", bearer)
	authURL := totpURL("users", "auth-with-totp")

	try := func(ip, code string) int {
		t.Helper()

		s, b := totpPasswordSignIn(env, "users", ceremonyIdentity)
		if s != http.StatusUnauthorized {
			t.Fatalf("password step: %d %v", s, b)
		}

		s, _ = env.doFrom(ip, http.MethodPost, authURL, map[string]any{"mfaId": b["mfaId"], "code": code}, "")

		return s
	}

	for i := range 6 {
		if s := try(fmt.Sprintf("198.51.100.%d", 100+i), backup[i]); s != http.StatusOK {
			t.Fatalf("right code %d: %d", i, s)
		}
	}

	for i := range 5 {
		if s := try(fmt.Sprintf("198.51.100.%d", i+1), "000000"); s != http.StatusBadRequest {
			t.Fatalf("wrong code %d: %d", i, s)
		}
	}

	if s := try("203.0.113.77", totpCode(t, secret, 1)); s != http.StatusTooManyRequests {
		t.Fatalf("after five wrong codes, from a sixth address: expected 429, got %d", s)
	}
}
