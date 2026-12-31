package core

import (
	"log/slog"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
)

// Fork-local: an erasure that does not end. The person was promised it, so
// somebody who can fix the cause has to hear about it.

// erasureStuckAfter is how long after its waiting period a request may stay
// open. All the attempts of the job fit in half of it.
const erasureStuckAfter = 2 * time.Hour

// reportStuckErasures logs the requests that are due for too long but still
// queued or running: a step that hangs, or a failure that could not be saved.
func reportStuckErasures(app App, now time.Time) {
	var reqs []*Record

	err := app.RecordQuery(CollectionNameDataRequests).
		AndWhere(dbx.HashExp{"type": DataRequestTypeErase}).
		AndWhere(dbx.In("state", stringsToAny(DataRequestStateQueued, DataRequestStateRunning)...)).
		All(&reqs)
	if err != nil {
		app.Logger().Warn("Failed to look for erasures that are stuck", "error", err)

		return
	}

	for _, req := range reqs {
		due := req.GetDateTime("graceUntil")
		if due.IsZero() {
			due = req.GetDateTime("created")
		}

		if now.Sub(due.Time()) < erasureStuckAfter {
			continue
		}

		app.Logger().Error("An erasure is stuck: it is still not done long after it was due",
			"request", req.Id, "state", req.GetString("state"), slog.Bool(OTelAlwaysAttr, true))

		// the log line repeats at every pass, the mail does not
		if key := "@erasureStuck:" + req.Id; !app.Store().Has(key) {
			app.Store().Set(key, true)
			tellSuperusersOfErasure(app, req)
		}
	}
}

// tellSuperusersOfErasure mails the superusers. It names the request only: the
// cause may quote personal data, and it is in the log and on the request.
func tellSuperusersOfErasure(app App, req *Record) {
	err := sendSystemAlertToAllSuperusers(app, "An account deletion did not finish",
		"Erasure request "+req.Id+" is not done. Personal data may still be there. "+
			"Look at it under /api/gdpr/erasures/"+req.Id+" and in the logs, fix the cause, "+
			"and ask for the deletion again if the request has failed.")
	if err != nil {
		app.Logger().Warn("Failed to tell the superusers about an erasure", "request", req.Id, "error", err)
	}
}
