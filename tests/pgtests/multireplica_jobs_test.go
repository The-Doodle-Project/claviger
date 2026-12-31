//go:build postgres

package pgtests

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/doodlemania2/claviger/apis"
	"github.com/doodlemania2/claviger/core"
	"github.com/doodlemania2/claviger/tools/replica"
	"github.com/doodlemania2/claviger/tools/types"
)

// A replica that starts (a rollout, a scale up) must not take over a request
// that another replica is working on.
func TestMultiReplicaStartLeavesARunningJobAlone(t *testing.T) {
	rs := newReplicas(t, 2)
	app := rs.apps[1]

	var db *sql.DB = app.ConcurrentDB().(*dbx.DB).DB()

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}

	requests, err := app.FindCollectionByNameOrId(core.CollectionNameDataRequests)
	if err != nil {
		t.Fatal(err)
	}

	for kind, lock := range map[string]string{
		core.DataRequestTypeErase:  "erasure-job",
		core.DataRequestTypeExport: "data-export-job",
	} {
		t.Run(kind, func(t *testing.T) {
			// the other replica: it holds the job and its request is running
			release, ok, err := replica.TryLock(context.Background(), db, lock)
			if err != nil || !ok {
				t.Fatalf("lock: %v %v", ok, err)
			}
			defer release()

			req := core.NewRecord(requests)
			req.Id = core.GenerateDefaultRandomId()
			req.SetRaw("created", types.NowDateTime())
			req.SetRaw("updated", types.NowDateTime())
			req.Set("dueAt", types.NowDateTime())
			req.Set("type", kind)
			req.Set("state", core.DataRequestStateRunning)
			req.Set("collectionRef", users.Id)
			req.Set("recordRef", "nobodynobodyxyz")
			if err := app.UnsafeWithoutHooks().SaveNoValidate(req); err != nil {
				t.Fatal(err)
			}

			router, err := apis.NewRouter(app)
			if err != nil {
				t.Fatal(err)
			}

			if err := app.OnServe().Trigger(&core.ServeEvent{App: app, Router: router, Server: &http.Server{}}); err != nil {
				t.Fatal(err)
			}

			var ran int
			if kind == core.DataRequestTypeErase {
				ran = core.ProcessErasures(app)
			} else {
				ran = core.ProcessDataExports(app)
			}

			fresh, err := app.FindRecordById(core.CollectionNameDataRequests, req.Id)
			if err != nil {
				t.Fatal(err)
			}

			if s := fresh.GetString("state"); s != core.DataRequestStateRunning || ran != 0 {
				t.Fatalf("the running request was taken over: state %q, ran %d", s, ran)
			}

			// nobody holds the job any more: the request was left by a crash
			release()
			release = func() {}

			if kind == core.DataRequestTypeErase {
				core.ProcessErasures(app)
			} else {
				core.ProcessDataExports(app)
			}

			eventually(t, replicaSyncWait, "the orphaned request to be picked up", func() bool {
				r, err := app.FindRecordById(core.CollectionNameDataRequests, req.Id)

				return err == nil && r.GetString("state") != core.DataRequestStateRunning
			})
		})
	}
}
