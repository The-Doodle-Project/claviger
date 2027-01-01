package core_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/doodlemania2/claviger/core"
	"github.com/doodlemania2/claviger/tools/hook"
)

// replayMails are the notices about a replay that did not run.
func (w *erWorld) replayMails() int {
	n := 0

	for _, m := range w.f.app.TestMailer.Messages() {
		if strings.Contains(m.Subject, "Erased people may be back") {
			n++
		}
	}

	return n
}

func runErasureJob(app core.App) {
	for _, job := range app.Cron().Jobs() {
		if job.Id() == "__clvErasureJob__" {
			job.Run()
		}
	}
}

// A replay that fails is told once, and the job tries again while the carried
// file is there.
func TestErasureReplayFailureIsMailedOnceAndRetried(t *testing.T) {
	w := newErWorld(t)
	app := w.app()
	path := filepath.Join(app.DataDir(), ".erasure_carry.json")
	rows := `,"rows":[{"subjectHash":"abc","erasedAt":"2026-12-31 00:00:00.000Z"}]}`

	if err := os.WriteFile(path, []byte(`{"secret":"c2hvcnQ="`+rows), 0o600); err != nil {
		t.Fatal(err)
	}

	_, _ = core.ReplayErasureLog(app)
	runErasureJob(app)

	if got := w.replayMails(); got != superuserCount(t, app) {
		t.Fatalf("expected one notice for each superuser, got %d", got)
	}

	// the cause is fixed: no restart is needed
	fixed := `{"secret":"MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE="` + rows
	if err := os.WriteFile(path, []byte(fixed), 0o600); err != nil {
		t.Fatal(err)
	}

	runErasureJob(app)

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the job did not import the carried log: %v", err)
	}
}

func TestErasureReplayWithoutItsSecretIsMailed(t *testing.T) {
	w := newErWorld(t)
	app := w.app()

	w.seed(t, core.CollectionNameErasureLog, map[string]any{"subjectHash": "abc", "erasedAt": "2026-12-31 00:00:00.000Z"})

	if _, err := core.ReplayErasureLog(app); err != nil {
		t.Fatal(err)
	}

	if got := w.replayMails(); got != superuserCount(t, app) {
		t.Errorf("expected one notice for each superuser, got %d", got)
	}
}

// A damaged carry file that an earlier restore left must not block the next
// restore. It is kept, and the start after the restore says so: the log line of
// the restore itself goes with the replaced auxiliary.db.
func TestErasureDamagedCarryFileDoesNotBlockARestore(t *testing.T) {
	w := newErWorld(t)
	app := w.app()
	requireSQLite(t, app)

	if err := app.CreateBackup("before.zip"); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(app.DataDir(), ".erasure_carry.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	// one kept by an earlier restore goes along
	if err := os.WriteFile(filepath.Join(app.DataDir(), ".erasure_carry.damaged-old"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	noExec(app)

	if err := app.RestoreBackup("before.zip"); err != nil {
		t.Fatalf("the restore is blocked: %v", err)
	}

	if err := app.ClearBootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}

	kept, err := filepath.Glob(filepath.Join(app.DataDir(), ".erasure_carry.damaged-*"))
	if err != nil || len(kept) != 2 {
		t.Fatalf("the damaged files must be kept: %v %v", kept, err)
	}

	if content, _ := os.ReadFile(kept[0]); string(content) != "{" {
		t.Errorf("the kept file changed: %q", content)
	}

	if _, err := core.ReplayErasureLog(app); err != nil {
		t.Fatal(err)
	}

	if got := w.replayMails(); got != superuserCount(t, app) {
		t.Errorf("expected one notice for each superuser, got %d", got)
	}
}

func TestErasureReplayNoticeSurvivesAMailFailure(t *testing.T) {
	w := newErWorld(t)
	app := w.app()

	tried := 0
	app.OnMailerSend().BindFunc(func(*core.MailerEvent) error {
		tried++

		return errors.New("the mail server is down")
	})

	// a marker that cannot be read or removed is reported all the same
	marker := filepath.Join(app.DataDir(), ".erasure_carry_failed")
	if err := os.MkdirAll(filepath.Join(marker, "x"), 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := core.ReplayErasureLog(app); err != nil {
		t.Fatal(err)
	}

	if tried != superuserCount(t, app) {
		t.Errorf("expected one try for each superuser, got %d", tried)
	}
}

// An account that cannot be looked at must not stop the erasure job.
func TestErasureReplayRetryGoesOnWhenAccountsCannotBeRead(t *testing.T) {
	w := newErWorld(t)
	app := w.app()
	requireSQLite(t, app)

	_, _ = w.erase(t, w.users["gwen"])

	path := filepath.Join(app.DataDir(), ".erasure_carry.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := app.DB().NewQuery("ALTER TABLE users RENAME TO users_gone").Execute(); err != nil {
		t.Fatal(err)
	}

	runErasureJob(app)

	if got := w.replayMails(); got != superuserCount(t, app) {
		t.Errorf("expected one notice for each superuser, got %d", got)
	}
}

// noExec keeps a restore from replacing the test process.
func noExec(app core.App) {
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
}

// A carried log that cannot be imported must fail the replay loudly and stay
// for the next start: dropping it would bring erased people back for good.
func TestErasureCarriedLogThatCannotBeImportedStays(t *testing.T) {
	w := newErWorld(t)
	app := w.app()
	path := filepath.Join(app.DataDir(), ".erasure_carry.json")
	rows := `,"rows":[{"subjectHash":"abc","erasedAt":"2026-12-31 00:00:00.000Z"}]}`

	for name, content := range map[string]string{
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
	noExec(app)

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

	// a person who cannot be queued is a failed replay, not a finished one
	if _, err := app.DB().NewQuery("CREATE TRIGGER noRequests BEFORE INSERT ON _dataRequests BEGIN SELECT RAISE(ABORT, 'no'); END").Execute(); err != nil {
		t.Fatal(err)
	}

	if n, err := core.ReplayErasureLog(app); err == nil || n != 0 {
		t.Fatalf("expected a failed replay: %d %v", n, err)
	}

	if _, err := app.DB().NewQuery("DROP TRIGGER noRequests").Execute(); err != nil {
		t.Fatal(err)
	}

	n, err := core.ReplayErasureLog(app)
	if err != nil || n != 1 {
		t.Fatalf("the person is back and must be erased again: %d %v", n, err)
	}

	if _, err := os.Stat(filepath.Join(app.DataDir(), ".erasure_carry.json")); !os.IsNotExist(err) {
		t.Fatalf("the carried log must be gone once it is imported: %v", err)
	}
}
