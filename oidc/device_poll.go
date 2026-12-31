package oidc

import (
	"context"
	"errors"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/doodlemania2/claviger/core"
	"github.com/zitadel/oidc/v3/pkg/op"
)

// GetDeviceAuthorizatonState implements op.DeviceAuthorizationStorage (the
// misspelling is the library's). It is the polling endpoint's brain:
// context.DeadlineExceeded means slow_down, an error access_denied, and the
// state says pending, denied, expired or done.
//
// "access_denied" is final for many devices: a poll that cannot be answered
// because storage failed asks the device to come back instead.
func (s *Store) GetDeviceAuthorizatonState(_ context.Context, clientID, deviceCode string) (*op.DeviceAuthorizationState, error) {
	state, err := s.pollDevice(clientID, deviceCode)
	if fault := (storageFault{}); errors.As(err, &fault) {
		s.app.Logger().Warn("A device flow poll could not be answered", "error", fault.cause.Error())

		return nil, context.DeadlineExceeded
	}

	return state, err
}

func (s *Store) pollDevice(clientID, deviceCode string) (*op.DeviceAuthorizationState, error) {
	row, err := s.deviceForPoll(clientID, deviceCode)
	if err != nil {
		return nil, err
	}

	if err := s.takePollSlot(row); err != nil {
		return nil, err
	}

	state := &op.DeviceAuthorizationState{
		ClientID: row.ClientId, Scopes: parseList(row.Scopes), Expires: row.Expires.Time(),
	}

	switch row.Status {
	case deviceStatusDenied:
		state.Denied = true
	case deviceStatusApproved:
		if row.Expires.Time().After(time.Now()) {
			return s.takeApproval(row, state)
		}
	case deviceStatusConsumed:
		state.Expires = time.Now().Add(-time.Second) // the code was used: it reads as expired
	}

	return state, nil
}

// deviceForPoll loads the authorization a client polls for.
func (s *Store) deviceForPoll(clientID, deviceCode string) (*deviceRow, error) {
	row, err := s.deviceByDeviceHash(hashToken(deviceCode))
	if errors.As(err, &storageFault{}) {
		return nil, err
	}
	if err != nil || row.ClientId != clientID {
		return nil, errNotFound
	}

	c, err := s.findClient(clientID)
	if errors.As(err, &storageFault{}) {
		return nil, err
	}
	if err != nil || !c.AllowDeviceFlow {
		return nil, errors.New("the client may not use the device authorization grant")
	}

	return row, nil
}

// takePollSlot notes the poll. Polling faster than the interval answers slow
// down and makes the interval longer.
func (s *Store) takePollSlot(row *deviceRow) error {
	interval := time.Duration(row.PollInterval) * time.Millisecond
	if interval <= 0 {
		interval = devicePollInterval
	}

	n, err := exec(s.app,
		"UPDATE {{"+core.CollectionNameOAuthDeviceCodes+"}} SET [[lastPoll]] = {:now} WHERE [[id]] = {:id} AND ([[lastPoll]] = '' OR [[lastPoll]] <= {:before})",
		dbx.Params{"now": nowString(), "id": row.Id, "before": dateString(time.Now().Add(-interval))})
	if err != nil {
		return storageFault{cause: err}
	}

	if n != 0 {
		return nil
	}

	next := min(interval+deviceSlowDownStep, maxPollInterval)

	_, _ = exec(s.app, "UPDATE {{"+core.CollectionNameOAuthDeviceCodes+"}} SET [[lastPoll]] = {:now}, [[pollInterval]] = {:iv} WHERE [[id]] = {:id}",
		dbx.Params{"now": nowString(), "iv": float64(next / time.Millisecond), "id": row.Id})

	return context.DeadlineExceeded
}

// takeApproval hands the approval of row to this poll, once.
func (s *Store) takeApproval(row *deviceRow, state *op.DeviceAuthorizationState) (*op.DeviceAuthorizationState, error) {
	// the account must still be good
	ended, err := s.grantEnded(row.Sid, row.ClientId, row.CollectionRef, row.Subject)
	if err != nil {
		return nil, storageFault{cause: err}
	}
	if ended {
		state.Denied = true

		return state, nil
	}

	// the first poll that sees the approval takes it: one device_code, one set of tokens
	took, err := exec(s.app,
		"UPDATE {{"+core.CollectionNameOAuthDeviceCodes+"}} SET [[status]] = {:consumed} WHERE [[id]] = {:id} AND [[status]] = {:approved}",
		dbx.Params{"consumed": deviceStatusConsumed, "approved": deviceStatusApproved, "id": row.Id})
	if err != nil {
		return nil, storageFault{cause: err}
	}

	if took != 1 {
		state.Expires = time.Now().Add(-time.Second)

		return state, nil
	}

	state.Done = true
	state.Subject = row.Subject
	state.AMR = parseList(row.Amr)
	state.AuthTime = row.AuthTime.Time()
	state.Audience = []string{row.ClientId}
	rememberDeviceExtra(state, deviceExtra{collection: row.CollectionRef, sid: row.Sid, acr: row.Acr, family: row.FamilyId})

	return state, nil
}
