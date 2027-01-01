package core

import (
	"context"
	"database/sql"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/doodlemania2/claviger/tools/replica"
)

// Fork-local: the background jobs with a "running" state on their rows. With
// several replicas, a row may only be called left behind by a crash while no
// replica works on the job.

const (
	erasureJobLock    = "erasure-job"
	dataExportJobLock = "data-export-job"
)

// holdJobAcrossReplicas takes the job for this replica, without waiting. ok is
// false while another replica holds it (or the database cannot say). With one
// replica it is always granted: the caller's own mutex is enough.
func holdJobAcrossReplicas(app App, name string) (release func(), ok bool) {
	noop := func() {}

	if !IsMultiReplica(app) {
		return noop, true
	}

	holder, isPool := app.ConcurrentDB().(interface{ DB() *sql.DB })
	if !isPool {
		return noop, false
	}

	release, ok, err := replica.TryLock(context.Background(), holder.DB(), name)
	if err != nil {
		app.Logger().Warn("Failed to take a job between the replicas", "job", name, "error", err.Error())

		return noop, false
	}

	if !ok {
		return noop, false
	}

	return release, true
}

// requeueRunningRequests puts the running requests of the type back in the
// queue. The caller knows that nobody is working on them.
func requeueRunningRequests(app App, requestType string) error {
	// (Checked with a read first: an UPDATE that matches nothing would reset
	// the connection's changes() counter, which the SQL endpoint reports for
	// DDL on the modernc driver.)
	n, err := app.CountRecords(CollectionNameDataRequests, dbx.HashExp{
		"type": requestType, "state": DataRequestStateRunning,
	})
	if err != nil || n == 0 {
		return err
	}

	_, err = app.NonconcurrentDB().Update(CollectionNameDataRequests,
		dbx.Params{"state": DataRequestStateQueued},
		dbx.HashExp{"type": requestType, "state": DataRequestStateRunning},
	).Execute()

	return err
}
