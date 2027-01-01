package apis_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/doodlemania2/claviger/core"
)

// A legal hold keeps the row of a one-time code, not the code itself.
func TestOTPOfAHeldPersonIsSingleUse(t *testing.T) {
	t.Parallel()

	env := newCeremonyEnv(t)

	users, err := env.app.FindCollectionByNameOrId("users")
	orgMust(t, err)
	users.MFA.Enabled = false
	users.OTP.Enabled = true
	orgMust(t, env.app.Save(users))

	user, err := env.app.FindAuthRecordByEmail("users", "test@example.com")
	orgMust(t, err)

	otp := core.NewOTP(env.app)
	otp.SetCollectionRef(user.Collection().Id)
	otp.SetRecordRef(user.Id)
	otp.SetPassword("12345678")
	orgMust(t, env.app.Save(otp))

	su, err := env.app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	orgMust(t, err)
	ctx := core.WithAuditContext(context.Background(), core.NewSelfAuditActor(su), "")
	_, err = core.PlaceLegalHold(env.app, ctx, su, core.LegalHoldInput{
		Scope: core.LegalHoldScopeSubject, Subject: user.Id, SubjectCollection: "users", Reason: "a test",
	})
	orgMust(t, err)

	body := map[string]any{"otpId": otp.Id, "password": "12345678"}
	if status, out := env.do(http.MethodPost, "/api/collections/users/auth-with-otp", body, ""); status != http.StatusOK {
		t.Fatalf("first use: %d %v", status, out)
	}
	if status, out := env.do(http.MethodPost, "/api/collections/users/auth-with-otp", body, ""); status == http.StatusOK {
		t.Fatalf("the code worked twice: %v", out)
	}
}
