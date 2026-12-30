package core_test

import (
	"errors"
	"testing"

	"github.com/doodlemania2/claviger/core"
	"github.com/doodlemania2/claviger/tests"
)

func banOf(t *testing.T, app core.App, user *core.Record) *core.Record {
	t.Helper()

	col, err := app.FindCollectionByNameOrId(core.CollectionNameBans)
	if err != nil {
		t.Fatal(err)
	}

	ban := core.NewRecord(col)
	ban.Set("collectionRef", user.Collection().Id)
	ban.Set("recordRef", user.Id)

	return ban
}

// an answer that could not be read is not "no ban"
func TestIsBannedWhenTheBansCannotBeRead(t *testing.T) {
	app, _ := tests.NewTestApp()
	defer app.Cleanup()

	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}

	if core.IsBanned(app, user) {
		t.Fatal("banned without a ban")
	}

	if _, err := app.NonconcurrentDB().NewQuery("ALTER TABLE {{_bans}} RENAME TO {{_bans_away}}").Execute(); err != nil {
		t.Fatal(err)
	}

	if !core.IsBanned(app, user) {
		t.Fatal("the account counts as not banned although nobody could look")
	}
}

// a ban that cannot end what the account holds is not stored
func TestBanIsAllOrNothing(t *testing.T) {
	app, _ := tests.NewTestApp()
	defer app.Cleanup()

	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}

	key := user.TokenKey()
	broken := true

	app.OnRecordUpdate("users").BindFunc(func(e *core.RecordEvent) error {
		if broken {
			return errors.New("the database is locked")
		}

		return e.Next()
	})

	if err := app.Save(banOf(t, app, user)); err == nil {
		t.Error("the ban reports success")
	}

	if core.IsBanned(app, user) {
		t.Error("a ban is stored that did not end the tokens")
	}

	broken = false

	if err := app.Save(banOf(t, app, user)); err != nil {
		t.Fatal(err)
	}

	fresh, err := app.FindRecordById("users", user.Id)
	if err != nil {
		t.Fatal(err)
	}

	if !core.IsBanned(app, user) || fresh.TokenKey() == key {
		t.Error("the second ban did not hold")
	}
}

func activeBan(t testing.TB, app core.App, collectionId, recordId string) *core.Record {
	t.Helper()

	ban, err := core.FindActiveBan(app, collectionId, recordId)
	if err != nil {
		t.Fatal(err)
	}

	return ban
}

// A legal hold keeps the rows of a person, not their access.
func TestBanOfAPersonUnderALegalHold(t *testing.T) {
	w := newErWorld(t)
	app := w.app()

	u := w.users["gwen"]
	other := w.users["ned"]

	codes := map[string]*core.OTP{}
	for _, r := range []*core.Record{u, other} {
		otp := core.NewOTP(app)
		otp.SetCollectionRef(r.Collection().Id)
		otp.SetRecordRef(r.Id)
		otp.SetPassword("12345678")
		if err := app.Save(otp); err != nil {
			t.Fatal(err)
		}
		codes[r.Id] = otp
	}

	if _, err := core.PlaceLegalHold(app, w.ctx, w.su, core.LegalHoldInput{
		Scope: core.LegalHoldScopeSubject, Subject: u.Id, SubjectCollection: "users", Reason: "a test",
	}); err != nil {
		t.Fatal(err)
	}

	w.seed(t, core.CollectionNameBans, map[string]any{"collectionRef": u.Collection().Id, "recordRef": u.Id, "reason": "a test"})

	if w.fresh(t, u).TokenKey() == u.TokenKey() {
		t.Error("the tokens of the banned person still work")
	}

	kept, err := app.FindOTPById(codes[u.Id].Id)
	if err != nil {
		t.Fatalf("the held row is gone: %v", err)
	}
	if kept.ValidatePassword("12345678") {
		t.Error("the code still works")
	}

	if untouched, err := app.FindOTPById(codes[other.Id].Id); err != nil || !untouched.ValidatePassword("12345678") {
		t.Errorf("the code of another person was touched: %v", err)
	}
}

// whatever a ban cannot reach, it is not stored and says so
func TestBanFailsWhenWhatTheAccountHoldsCannotBeEnded(t *testing.T) {
	for _, table := range []string{core.CollectionNameSessions, core.CollectionNameAPIKeys} {
		t.Run(table, func(t *testing.T) {
			app, _ := tests.NewTestApp()
			defer app.Cleanup()

			user, err := app.FindAuthRecordByEmail("users", "test@example.com")
			if err != nil {
				t.Fatal(err)
			}

			if _, err := app.NonconcurrentDB().NewQuery("ALTER TABLE {{" + table + "}} RENAME TO {{_away}}").Execute(); err != nil {
				t.Fatal(err)
			}

			if err := app.Save(banOf(t, app, user)); err == nil {
				t.Error("the ban reports success")
			}

			if core.IsBanned(app, user) {
				t.Error("a ban is stored that ended nothing")
			}
		})
	}
}

// a ban of an account that went away meanwhile has nothing left to end
func TestBanOfAGoneAccountIsStored(t *testing.T) {
	app, _ := tests.NewTestApp()
	defer app.Cleanup()

	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}

	ban := banOf(t, app, user)
	ban.Set("recordRef", "gone00000000000")

	if err := app.SaveNoValidate(ban); err != nil {
		t.Fatal(err)
	}

	if banned, err := core.CheckBanned(app, nil); banned || err != nil {
		t.Errorf("nobody is banned: %v %v", banned, err)
	}
}
