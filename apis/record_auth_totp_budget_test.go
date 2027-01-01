package apis_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/doodlemania2/claviger/core"
)

// The guesses at the second step of a sign-in are counted per account, whatever
// address or sign-in attempt they come from; right codes do not count.
// The code checks of a signed-in person count per account too: a stolen token
// with many addresses must not get a budget per address.
func TestTOTPManageBudgetIsPerAccount(t *testing.T) {
	t.Parallel()

	env := newCeremonyEnv(t)
	bearer := totpBearer(t, env, "users", ceremonyIdentity)
	totpEnroll(t, env, "users", bearer)

	for i, action := range []string{"disable", "backup-codes", "disable", "backup-codes", "disable", "backup-codes"} {
		status, _ := env.doFrom(fmt.Sprintf("198.51.100.%d", i+1), http.MethodPost, totpURL("users", "totp/"+action), map[string]any{"code": "000000"}, bearer)

		want := http.StatusBadRequest
		if i == 5 {
			want = http.StatusTooManyRequests
		}
		if status != want {
			t.Fatalf("wrong code %d (%s): expected %d, got %d", i+1, action, want, status)
		}
	}
}

// A check that fails on our side gives the attempt back.
func TestTOTPBudgetIsNotSpentByAServerError(t *testing.T) {
	t.Parallel()

	env := newCeremonyEnv(t)
	bearer := totpBearer(t, env, "users", ceremonyIdentity)
	_, backup := totpEnroll(t, env, "users", bearer)

	env.app.OnRecordUpdateExecute(core.CollectionNameTOTPs).BindFunc(func(e *core.RecordEvent) error {
		return errors.New("disk full")
	})

	for i := range 7 {
		s, b := totpPasswordSignIn(env, "users", ceremonyIdentity)
		if s != http.StatusUnauthorized {
			t.Fatalf("password step: %d %v", s, b)
		}

		status, _ := env.doFrom(fmt.Sprintf("198.51.100.%d", 20+i), http.MethodPost, totpURL("users", "auth-with-totp"), map[string]any{"mfaId": b["mfaId"], "code": backup[i]}, "")
		if status != http.StatusInternalServerError {
			t.Fatalf("attempt %d: expected 500, got %d", i+1, status)
		}
	}
}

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
