package oidc

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/doodlemania2/claviger/core"
)

// Fork-local (Claviger #71): may the account behind a grant still go on?

// grantEnded reports whether a grant is over: the session, the account or its
// place in the client's organization is gone. An error means that nobody knows:
// refuse, but end nothing for good.
func (s *Store) grantEnded(sid, clientID, collectionRef, subject string) (bool, error) {
	err := s.accountAlive(sid, collectionRef, subject)
	if err == nil {
		err = s.clientOrgStillOK(clientID, collectionRef, subject)
	}

	if errors.Is(err, errAccountUnknown) {
		return false, err
	}

	return err != nil, nil
}

// ssoAccount returns the account of a browser's sign-in, or nil when it is not
// to be offered. The row is dropped when the sign-in is over, not when the
// database could not say.
func (s *Store) ssoAccount(row *ssoRow, value string) *core.Record {
	err := s.accountAlive(row.Sid, row.CollectionRef, row.Subject)
	if err == nil {
		var account *core.Record

		if account, err = s.accountOf(row.CollectionRef, row.Subject); err == nil {
			return account
		}
	}

	if errors.Is(err, errAccountUnknown) || errors.Is(err, errStorage) {
		s.app.Logger().Error("Failed to check a signed-in account, it is not offered", "error", err)
	} else {
		s.ssoDrop(value)
	}

	return nil
}

// errAccountUnknown: the database did not say whether the account may go on.
// Refuse, but end nothing for good.
var errAccountUnknown = errors.New("the state of the account could not be read")

// accountAlive reports whether the Claviger session behind a grant is still
// valid and its account exists and is not banned.
func (s *Store) accountAlive(sid, collectionRef, subject string) error {
	rec, err := s.app.FindRecordById(collectionRef, subject)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("account not found")
	}

	if err != nil {
		return fmt.Errorf("%w: %w", errAccountUnknown, err)
	}

	banned, err := core.CheckBanned(s.app, rec)
	if err != nil {
		return fmt.Errorf("%w: %w", errAccountUnknown, err)
	}

	if banned {
		return errors.New("account is banned")
	}

	if sid == "" {
		return errors.New("no session")
	}

	err = core.ValidateSession(s.app, sid, rec.Collection().Id, rec.Id)
	if err != nil && !errors.Is(err, core.ErrInvalidSession) {
		return fmt.Errorf("%w: %w", errAccountUnknown, err)
	}

	return err
}

// clientOrgStillOK re-checks the org binding of a client for a live grant. It is
// an [errAccountUnknown] when the database did not say.
func (s *Store) clientOrgStillOK(clientID, collectionRef, subject string) error {
	client, err := s.findClient(clientID)
	if err == nil && client.OrgID != "" {
		var account *core.Record

		if account, err = s.accountOf(collectionRef, subject); err == nil {
			err = s.orgBoundOK(client, account)
		}
	} else if !errors.Is(err, errStorage) {
		return nil // not bound; an unknown client is refused elsewhere
	}

	if errors.Is(err, errStorage) {
		return fmt.Errorf("%w: %w", errAccountUnknown, err)
	}

	return err
}
