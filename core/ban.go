package core

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/doodlemania2/claviger/tools/hook"
	"github.com/doodlemania2/claviger/tools/types"
)

// Fork-local (Claviger #93): bans.
//
// A ban is a row in the hidden _bans collection (at most one per auth
// record), so user collections need no schema change. While a ban is active
// (no "until", or "until" in the future) the account cannot sign in, its API
// keys stop working and no reset email is sent.
//
// Creating or changing a ban revokes the account's sessions and API keys and
// rotates its tokenKey, in one transaction with the ban: when one of them fails
// the ban is not stored and the caller gets the error. The rotation is what
// kills tokens issued before sessions existed (they carry no sid and are not
// checked per request), plus any outstanding file or reset tokens.

const CollectionNameBans = "_bans"

// FindActiveBan returns the active ban of the auth record, or nil when there is
// none. An error means that nobody knows: do not let the account in.
func FindActiveBan(app App, collectionId, recordId string) (*Record, error) {
	bans, err := app.FindAllRecords(CollectionNameBans, dbx.HashExp{
		"collectionRef": collectionId,
		"recordRef":     recordId,
	})
	if err != nil {
		return nil, fmt.Errorf("reading the bans of an account: %w", err)
	}

	now := time.Now()
	for _, b := range bans {
		until := b.GetDateTime("until")
		if until.IsZero() || until.Time().After(now) {
			return b, nil
		}
	}

	return nil, nil
}

// CheckBanned reports whether the auth record has an active ban. Use it where a
// failed read must not be taken for a ban, because something would be ended or
// told to the person for good.
func CheckBanned(app App, authRecord *Record) (bool, error) {
	if authRecord == nil {
		return false, nil
	}

	ban, err := FindActiveBan(app, authRecord.Collection().Id, authRecord.Id)

	return ban != nil, err
}

// IsBanned reports whether the auth record is to be kept out: it has an active
// ban, or the bans could not be read.
func IsBanned(app App, authRecord *Record) bool {
	banned, err := CheckBanned(app, authRecord)
	if err != nil {
		app.Logger().Error("Failed to check whether an account is banned, it is kept out", "error", err, "recordId", authRecord.Id)

		return true
	}

	return banned
}

// DeleteExpiredBans deletes the bans whose "until" passed before the cutoff.
func DeleteExpiredBans(app App, before time.Time) (int64, error) {
	res, err := app.NonconcurrentDB().Delete(CollectionNameBans,
		dbx.NewExp("[[until]] != '' AND [[until]] < {:cutoff}", dbx.Params{
			"cutoff": before.UTC().Format(types.DefaultDateLayout),
		}),
	).Execute()
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}

func (app *BaseApp) registerBanHooks() {
	enforce := &hook.Handler[*RecordEvent]{
		Id: "__pbBanEnforce__",
		Func: func(e *RecordEvent) error {
			err := runOwnerHookOnce(e, func(txApp App) error {
				if err := e.Next(); err != nil {
					return err
				}

				return enforceBan(txApp, e.Record.GetString("collectionRef"), e.Record.GetString("recordRef"))
			})
			if err == nil {
				// again after the commit: a request may have cached a live row in between
				InvalidateSessionCache(e.App)
			}

			return err
		},
	}

	app.OnRecordCreateExecute(CollectionNameBans).Bind(enforce)
	app.OnRecordUpdateExecute(CollectionNameBans).Bind(enforce)
}

// enforceBan ends what the banned account holds: sessions, API keys and tokens.
func enforceBan(txApp App, collectionId, recordId string) error {
	if _, err := RevokeSessions(txApp, collectionId, recordId, SessionRevokedBanned, ""); err != nil {
		return fmt.Errorf("revoking the sessions of a banned account: %w", err)
	}

	target, err := txApp.FindRecordById(collectionId, recordId)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // the account is gone, and its tokens with it
	}
	if err != nil {
		return fmt.Errorf("loading a banned account: %w", err)
	}

	ctxApp := txApp.WithContext(txApp.Context())

	// here too, not only through the owner hook of the rotation below
	if err := RevokeAPIKeysByRecord(ctxApp, target); err != nil {
		return fmt.Errorf("revoking the API keys of a banned account: %w", err)
	}

	target.RefreshTokenKey()

	if err := ctxApp.SaveNoValidate(target); err != nil {
		return fmt.Errorf("rotating the token key of a banned account: %w", err)
	}

	return nil
}
