package core

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/doodlemania2/claviger/tools/security"
)

// Fork-local: after a restore, erased people are back until the replay of the
// erasure log has run. A replay that does not run has to be loud.

const (
	// erasureDamagedPrefix starts the name of a carry file that could not be read.
	erasureDamagedPrefix = ".erasure_carry.damaged-"
	// erasureCarryFailedFile tells the start after a restore that the restore
	// could not carry the whole log: what it logged went with auxiliary.db.
	erasureCarryFailedFile = ".erasure_carry_failed"

	erasureCarryFailedMsg  = "The erasure log could not be carried over the restore; repeat the erasures made since the backup by hand"
	erasureReplayFailedMsg = "Failed to replay the erasure log"
	erasureNoSecretMsg     = "The erasure log has rows but the erasure secret is missing; the replay is skipped. Restore the _params row \"erasureSecret\" from the backup of this database."

	erasureReplayToldKey  = "@erasureReplayTold"
	erasureReplayRetryKey = "@erasureReplayRetry"
)

var erasureReplayMu sync.Mutex

// loudErasureError logs an error that reaches the log sink at any level.
func loudErasureError(app App, msg string, attrs ...any) {
	app.Logger().Error(msg, append(attrs, slog.Bool(OTelAlwaysAttr, true))...)
}

// tellSuperusersOfReplay mails the superusers, once per start. The mail names
// nobody: the cause is in the log.
func tellSuperusersOfReplay(app App) {
	if app.Store().Has(erasureReplayToldKey) {
		return
	}
	app.Store().Set(erasureReplayToldKey, true)

	err := sendSystemAlertToAllSuperusers(app, "Erased people may be back",
		"The erasure log could not be applied in full. If a backup was restored, accounts that were erased "+
			"may be there again. Look for \"erasure log\" in the logs of the server and fix the cause.")
	if err != nil {
		app.Logger().Warn("Failed to tell the superusers about the erasure log", "error", err)
	}
}

// ReplayErasureLog finds the people in the log who are back (a restore of an
// older backup) and queues their erasure again. A failure is logged and
// mailed here, and the erasure job tries again.
func ReplayErasureLog(app App) (int, error) {
	reportFailedCarry(app)

	found, err := replayErasureLog(app)
	if err != nil {
		app.Store().Set(erasureReplayRetryKey, true)
		loudErasureError(app, erasureReplayFailedMsg, "error", err.Error())
		tellSuperusersOfReplay(app)

		return found, err
	}

	app.Store().Remove(erasureReplayRetryKey)

	return found, nil
}

// retryErasureReplay runs the replay again while the carried file is still
// there, or the last one failed.
func retryErasureReplay(app App) {
	_, err := os.Stat(filepath.Join(app.DataDir(), erasureCarryFile))
	if errors.Is(err, fs.ErrNotExist) && !app.Store().Has(erasureReplayRetryKey) {
		return
	}

	replayErasures(app)
}

// replayErasures runs what a restore owes. One replica does it.
func replayErasures(app App) {
	if !erasureReplayMu.TryLock() {
		return
	}
	defer erasureReplayMu.Unlock()

	release, ok := holdJobAcrossReplicas(app, erasureJobLock)
	if !ok {
		return
	}
	defer release()

	_, _ = ReplayErasureLog(app) // logs and mails its own failure

	if err := BlankErasedAccounts(app); err != nil {
		app.Logger().Error("Failed to empty the accounts erased earlier", "error", err)
	}
}

// keepDamagedCarry moves a carry file that cannot be read into dir, under
// another name.
func keepDamagedCarry(app App, dir string) error {
	name := erasureDamagedPrefix + time.Now().UTC().Format("20060102150405") + "-" + security.RandomString(6)

	return os.Rename(filepath.Join(app.DataDir(), erasureCarryFile), filepath.Join(dir, name))
}

// carryDamagedFiles takes the files kept aside earlier along to dir: the
// current data dir is deleted after the restore.
func carryDamagedFiles(app App, dir string) error {
	kept, err := filepath.Glob(filepath.Join(app.DataDir(), erasureDamagedPrefix+"*"))
	if err != nil {
		return err
	}

	for _, path := range kept {
		if err := os.Rename(path, filepath.Join(dir, filepath.Base(path))); err != nil {
			return err
		}
	}

	return nil
}

// markFailedCarry reports a restore that lost a part of the log: on stderr,
// which outlives the process, and in a file for the start that follows.
func markFailedCarry(app App, dir string, cause error) error {
	loudErasureError(app, erasureCarryFailedMsg, "error", cause.Error())
	fmt.Fprintf(os.Stderr, "ERROR %s: %v\n", erasureCarryFailedMsg, cause)

	return os.WriteFile(filepath.Join(dir, erasureCarryFailedFile), []byte(cause.Error()), 0o600)
}

// reportFailedCarry reports what the last restore left in the marker file.
func reportFailedCarry(app App) {
	path := filepath.Join(app.DataDir(), erasureCarryFailedFile)

	cause, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}

	loudErasureError(app, erasureCarryFailedMsg, "error", string(cause))
	tellSuperusersOfReplay(app)

	if err := os.Remove(path); err != nil {
		app.Logger().Warn("Failed to remove the marker of a failed carry", "error", err.Error())
	}
}
