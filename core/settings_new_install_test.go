package core_test

import (
	"testing"

	"github.com/doodlemania2/claviger/core"
	_ "github.com/doodlemania2/claviger/migrations"
)

func newInstallApp(t *testing.T, dir string) *core.BaseApp {
	t.Helper()

	app := core.NewBaseApp(core.BaseAppConfig{DataDir: dir})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := app.RunAllMigrations(); err != nil {
		t.Fatal(err)
	}
	if err := app.ReloadSettings(); err != nil {
		t.Fatal(err)
	}

	return app
}

// The per-address sign-in rule leaves room for people behind one address; the
// per-account lockout is what stays strict, so a new install starts with both.
func TestNewInstallSignInLimits(t *testing.T) {
	dir := t.TempDir()
	app := newInstallApp(t, dir)

	rule, ok := app.Settings().RateLimits.FindRateLimitRule([]string{"*:auth"})
	if !ok || rule.MaxRequests != 60 || rule.Duration != 60 {
		t.Fatalf("Expected *:auth to be 60 per 60s, got %v (%v)", rule, ok)
	}

	want := core.AccountLockoutConfig{MaxFailures: 10, WindowSeconds: 900}
	if got := app.Settings().AccountLockout; got != want {
		t.Fatalf("Expected lockout %+v, got %+v", want, got)
	}

	// stored, and an admin's choice to switch it off survives a restart
	app.Settings().AccountLockout = core.AccountLockoutConfig{}
	if err := app.Save(app.Settings()); err != nil {
		t.Fatal(err)
	}
	if err := app.ResetBootstrapState(); err != nil {
		t.Fatal(err)
	}

	again := newInstallApp(t, dir)
	defer again.ResetBootstrapState()
	if again.Settings().AccountLockout.Enabled() {
		t.Fatal("Expected the switched off lockout to stay off after a restart")
	}
}

// Settings stored before the lockout existed have no accountLockout key: an
// update must not switch it on, nor change the stored sign-in rule.
func TestExistingInstallKeepsSignInLimits(t *testing.T) {
	dir := t.TempDir()
	app := newInstallApp(t, dir)

	_, err := app.DB().NewQuery(`UPDATE _params SET value = json_set(json_remove(value, '$.accountLockout'),
		'$.rateLimits.rules', json('[{"label":"*:auth","audience":"","duration":3,"maxRequests":2}]')) WHERE id = 'settings'`).Execute()
	if err != nil {
		t.Fatal(err)
	}
	if err := app.ResetBootstrapState(); err != nil {
		t.Fatal(err)
	}

	again := newInstallApp(t, dir)
	defer again.ResetBootstrapState()

	if again.Settings().AccountLockout.Enabled() {
		t.Fatal("Expected the lockout to stay off for an existing install")
	}
	if rule, _ := again.Settings().RateLimits.FindRateLimitRule([]string{"*:auth"}); rule.MaxRequests != 2 || rule.Duration != 3 {
		t.Fatalf("Expected the stored rule to stay, got %v", rule)
	}
}
