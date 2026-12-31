package core_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/doodlemania2/claviger/core"
	"github.com/doodlemania2/claviger/tools/hook"
)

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
