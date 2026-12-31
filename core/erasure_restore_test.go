package core_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/doodlemania2/claviger/core"
	"github.com/doodlemania2/claviger/tools/hook"
)

// A carried log that cannot be imported must fail the replay loudly and stay
// for the next start: dropping it would bring erased people back for good.
func TestErasureCarriedLogThatCannotBeImportedStays(t *testing.T) {
	w := newErWorld(t)
	app := w.app()
	path := filepath.Join(app.DataDir(), ".erasure_carry.json")
	rows := `,"rows":[{"subjectHash":"abc","erasedAt":"2026-12-31 00:00:00.000Z"}]}`

	for name, content := range map[string]string{
		"not JSON":       "{",
		"a short secret": `{"secret":"c2hvcnQ="` + rows,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := core.ReplayErasureLog(app); err == nil {
			t.Errorf("%s: the replay must fail", name)
		}

		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s: the file must stay: %v", name, err)
		}
	}
}

// A backup of another install has another secret: the rows are imported, and
// match nobody.
func TestErasureCarriedLogOfAnotherSecretIsImported(t *testing.T) {
	w := newErWorld(t)
	app := w.app()
	path := filepath.Join(app.DataDir(), ".erasure_carry.json")

	_, _ = w.erase(t, w.users["gwen"]) // makes the secret of this install

	content := `{"secret":"MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE=","rows":[{"subjectHash":"abc","erasedAt":"2026-12-31 00:00:00.000Z"}]}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := core.ReplayErasureLog(app); err != nil {
		t.Fatal(err)
	}

	if _, err := app.FindFirstRecordByData(core.CollectionNameErasureLog, "subjectHash", "abc"); err != nil {
		t.Errorf("the row was not imported: %v", err)
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("an imported file must be gone: %v", err)
	}
}

// The real thing, not an account edited back by hand: a restore of a backup
// that is older than the erasure also replaces the erasure log and its secret.
func TestErasureIsRepeatedAfterAnOwnRestore(t *testing.T) {
	w := newErWorld(t)
	app := w.app()
	requireSQLite(t, app)

	gwen := w.users["gwen"]

	if err := app.CreateBackup("before.zip"); err != nil {
		t.Fatal(err)
	}

	_, _ = w.erase(t, gwen)
	if !core.IsErasedAccount(w.fresh(t, gwen)) {
		t.Fatal("setup")
	}

	// everything of the restore but the exec of a new process
	app.OnTerminate().Bind(&hook.Handler[*core.TerminateEvent]{
		Id:       "__testNoExec__",
		Priority: -1000,
		Func: func(e *core.TerminateEvent) error {
			if e.IsRestart {
				return nil
			}
			return e.Next()
		},
	})

	if err := app.RestoreBackup("before.zip"); err != nil {
		t.Fatal(err)
	}
	if err := app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}

	if core.IsErasedAccount(w.fresh(t, gwen)) {
		t.Fatal("setup: the restore brings the account back")
	}

	n, err := core.ReplayErasureLog(app)
	if err != nil || n != 1 {
		t.Fatalf("the person is back and must be erased again: %d %v", n, err)
	}

	if _, err := os.Stat(filepath.Join(app.DataDir(), ".erasure_carry.json")); !os.IsNotExist(err) {
		t.Fatalf("the carried log must be gone once it is imported: %v", err)
	}
}
