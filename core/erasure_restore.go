package core

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/doodlemania2/claviger/tools/types"
)

// Fork-local: a zip restore replaces data.db, and with it the erasure log and
// its secret. Both are carried over in a file next to the restored database,
// which the replay imports at the next start. Snapshot and pg_restore restores
// do not pass through here (docs/erasure.md).

const erasureCarryFile = ".erasure_carry.json"

type erasureCarry struct {
	Secret string            `json:"secret"`
	Rows   []erasureCarryRow `json:"rows"`
}

type erasureCarryRow struct {
	SubjectHash string   `json:"subjectHash"`
	ErasedAt    string   `json:"erasedAt"`
	Collections []string `json:"collections"`
}

// carryErasureLog writes the erasure log of app into dir, the data dir that is
// about to replace the current one.
func carryErasureLog(app App, dir string) error {
	path := filepath.Join(dir, erasureCarryFile)

	// never trust one that came with the archive
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	// never trust these either
	_ = os.Remove(filepath.Join(dir, erasureCarryFailedFile))

	carry, lost, err := pendingErasureCarry(app, dir)
	if err != nil {
		return err
	}

	if err := carryDamagedFiles(app, dir); err != nil {
		return err
	}

	if err := carry.addLog(app); err != nil {
		lost = errors.Join(lost, err)
	}

	if lost != nil {
		if err := markFailedCarry(app, dir, lost); err != nil {
			return err
		}
	}

	if len(carry.Rows) == 0 {
		return nil
	}

	out, err := json.Marshal(carry)
	if err != nil {
		return err
	}

	return os.WriteFile(path, out, 0o600)
}

// pendingErasureCarry returns what an earlier restore left and no start has
// imported yet. A restore is how a damaged database is recovered, so a carry file
// that cannot be read is kept aside and reported in lost instead of blocking it.
func pendingErasureCarry(app App, dir string) (carry *erasureCarry, lost, err error) {
	carry, err = readErasureCarry(app)
	if err == nil {
		return carry, nil, nil
	}

	lost = fmt.Errorf("the carry file of an earlier restore is damaged and kept aside: %w", err)

	return &erasureCarry{}, lost, keepDamagedCarry(app, dir)
}

// readErasureCarry reads the carried file of app, empty when there is none.
func readErasureCarry(app App) (*erasureCarry, error) {
	carry := &erasureCarry{}

	raw, err := os.ReadFile(filepath.Join(app.DataDir(), erasureCarryFile))
	if errors.Is(err, fs.ErrNotExist) {
		return carry, nil
	}
	if err != nil {
		return nil, err
	}

	return carry, json.Unmarshal(raw, carry)
}

// addLog adds the erasure log of app and its secret.
func (carry *erasureCarry) addLog(app App) error {
	if !ErasureAvailable(app) {
		return nil
	}

	logRows, err := app.FindAllRecords(CollectionNameErasureLog)
	if err != nil || len(logRows) == 0 {
		return err
	}

	// without the secret the rows match nobody: the replay says so at start
	secret, err := erasureSecret(app, false)
	if err != nil {
		return err
	}

	carry.Secret = base64.StdEncoding.EncodeToString(secret)

	for _, r := range logRows {
		carry.Rows = append(carry.Rows, erasureCarryRow{
			SubjectHash: r.GetString("subjectHash"),
			ErasedAt:    r.GetString("erasedAt"),
			Collections: r.GetStringSlice("collections"),
		})
	}

	return nil
}

// readyForErasureReplay reports whether there can be anything to replay, after
// importing what a restore carried over.
func readyForErasureReplay(app App) (bool, error) {
	if !ErasureAvailable(app) {
		return false, nil
	}

	if err := importCarriedErasureLog(app); err != nil {
		return false, fmt.Errorf("failed to import the erasure log carried over a restore: %w", err)
	}

	return true, nil
}

// importCarriedErasureLog adds the rows a restore carried over to the log of
// the restored database. The file stays until everything in it is stored.
func importCarriedErasureLog(app App) error {
	path := filepath.Join(app.DataDir(), erasureCarryFile)

	carry, err := readErasureCarry(app)
	if err != nil || len(carry.Rows) == 0 {
		return err
	}

	if err := restoreErasureSecret(app, carry.Secret); err != nil {
		return err
	}

	col, err := app.FindCachedCollectionByNameOrId(CollectionNameErasureLog)
	if err != nil {
		return err
	}

	for _, row := range carry.Rows {
		_, err := app.FindFirstRecordByData(col, "subjectHash", row.SubjectHash)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		rec := NewRecord(col)
		rec.Id = GenerateDefaultRandomId() // saved without hooks: nothing else sets it
		rec.SetRaw("created", types.NowDateTime())
		rec.SetRaw("updated", types.NowDateTime())
		rec.Set("subjectHash", row.SubjectHash)
		rec.Set("erasedAt", row.ErasedAt)
		rec.Set("collections", row.Collections)

		if err := app.UnsafeWithoutHooks().Save(rec); err != nil {
			return err
		}
	}

	return os.Remove(path)
}

// restoreErasureSecret stores the carried secret when the restored database has
// none (a backup older than the first erasure). A different one means a backup
// of another install, whose people the carried hashes cannot match.
func restoreErasureSecret(app App, encoded string) error {
	secret, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(secret) < 32 {
		return fmt.Errorf("the carried erasure secret is unreadable")
	}

	current, err := erasureSecret(app, false)
	if err == nil {
		if !bytes.Equal(current, secret) {
			app.Logger().Warn("The restored database has another erasure secret; the carried erasure log rows cannot match it")
		}

		return nil
	}
	if !errors.Is(err, ErrErasureSecretMissing) {
		return err
	}

	value, err := json.Marshal(encoded)
	if err != nil {
		return err
	}

	param := &Param{Value: types.JSONRaw(value)}
	param.Id = erasureSecretKey
	param.MarkAsNew()

	// without hooks: nothing may audit, broadcast or log the value
	if err := app.UnsafeWithoutHooks().Save(param); err != nil {
		return err
	}

	app.Store().Set(erasureSecretStoreKey, secret)

	return nil
}
