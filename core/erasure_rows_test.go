package core_test

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/doodlemania2/claviger/core"
)

// rowsWorld is an account with a linked sign-in whose row cannot be deleted
// while broken is true; tries counts the refused attempts.
func rowsWorld(t *testing.T) (w *erWorld, u *core.Record, broken *atomic.Bool, tries *atomic.Int32) {
	t.Helper()

	w, broken, tries = newErWorld(t), new(atomic.Bool), new(atomic.Int32)
	hostedKEK(t, w, true)
	hostedPolicy(t, w, core.ErasurePolicy{GraceDays: zero(), SkipEmail: true})

	broken.Store(true)

	w.app().OnRecordDelete(core.CollectionNameExternalAuths).BindFunc(func(e *core.RecordEvent) error {
		if broken.Load() {
			tries.Add(1)

			return errors.New("the table is locked")
		}

		return e.Next()
	})

	u = w.fresh(t, w.users["mix"])
	w.linkApple(t, u)

	return w, u, broken, tries
}

func (w *erWorld) links(t *testing.T, u *core.Record) int {
	t.Helper()

	return w.count(t, core.CollectionNameExternalAuths, "recordRef='"+u.Id+"'")
}

func TestErasureThatCannotDeleteARowIsNotDeleted(t *testing.T) {
	w, u, broken, _ := rowsWorld(t)

	req := w.finish(t, w.hosted(t, hostedInput(w, u)).Id)

	if s := hostedStatus(t, w); s != core.ErasureStatusFailed+":"+core.ErasureCodeInternal {
		t.Errorf("the app is told %q", s)
	}

	if req.GetString("state") != core.DataRequestStateFailed || req.GetString("error") == "" {
		t.Errorf("state %q, error %q", req.GetString("state"), req.GetString("error"))
	}

	if w.links(t, u) != 1 {
		t.Fatal("the row must still be there in this test")
	}

	// the account stays, locked, so that the erasure can be asked for again
	if core.IsErasedAccount(w.fresh(t, u)) {
		t.Error("the account is gone, and with it the way to its rows")
	}

	if !core.IsBanned(w.app(), u) {
		t.Error("the account is open again")
	}

	broken.Store(false)

	again, res := w.erase(t, w.fresh(t, u))
	if again.GetString("state") != core.DataRequestStateDone || w.links(t, u) != 0 || !core.IsErasedAccount(w.fresh(t, u)) {
		t.Errorf("the second request: state %q, %d rows left, result %+v", again.GetString("state"), w.links(t, u), res)
	}
}

func TestErasureTriesAFailedRowAgain(t *testing.T) {
	w, u, broken, tries := rowsWorld(t)

	id := w.hosted(t, hostedInput(w, u)).Id

	// the first attempt may run in the background
	for end := time.Now().Add(20 * time.Second); tries.Load() == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		core.ProcessErasures(w.app())
	}

	if tries.Load() == 0 {
		t.Fatal("no attempt was made")
	}

	broken.Store(false)

	req := w.finish(t, id)
	res := erResult(t, req)

	if req.GetString("state") != core.DataRequestStateDone || len(res.Errors) != 0 {
		t.Errorf("state %q, result %+v", req.GetString("state"), res)
	}

	if w.links(t, u) != 0 {
		t.Error("the row is still there")
	}

	if s := hostedStatus(t, w); s != core.ErasureStatusDeleted {
		t.Errorf("status %q", s)
	}
}

// A collection whose rows are found through the person's household row is still
// found after its first run failed.
func TestErasureFindsTheRowsOfAFailedStepAgain(t *testing.T) {
	w := newErWorld(t)
	app := w.app()

	u := w.fresh(t, w.users["yan"])

	member, err := app.FindFirstRecordByData(core.CollectionNameHouseholdMembers, "user", u.Id)
	if err != nil {
		t.Fatal(err)
	}

	col := core.NewBaseCollection("app_visits")
	col.Fields.Add(&core.TextField{Name: "member"}, &core.TextField{Name: "note"})
	mustSave(t, app, col)

	w.seed(t, core.CollectionNameDataMap, map[string]any{
		"collection": "app_visits", "treatment": core.DataMapTreatmentErase,
		"subjectPaths": []string{"member~" + core.CollectionNameHouseholdMembers + ".user"},
	})

	visit := w.seed(t, "app_visits", map[string]any{"member": member.Id, "note": "about the person"})

	var tries atomic.Int32

	app.OnRecordDelete("app_visits").BindFunc(func(e *core.RecordEvent) error {
		if tries.Add(1) == 1 {
			return errors.New("the table is locked")
		}

		return e.Next()
	})

	req := w.finish(t, w.request(t, u, zero()).Id)

	if tries.Load() < 2 {
		t.Errorf("the row was tried %d times", tries.Load())
	}

	if _, err := app.FindRecordById("app_visits", visit.Id); err == nil {
		t.Errorf("state %q and the row is still there", req.GetString("state"))
	}
}

// A row that cannot go, because something that would go with it is under a
// hold, is listed as kept; the rest of the erasure goes on.
func TestErasureListsARowKeptByTheHoldOfAnother(t *testing.T) {
	w := newErWorld(t)
	app := w.app()
	u := w.fresh(t, w.users["yan"])

	docs := core.NewBaseCollection("app_docs")
	docs.Fields.Add(&core.TextField{Name: "owner"})
	mustSave(t, app, docs)

	pages := core.NewBaseCollection("app_pages")
	pages.Fields.Add(&core.RelationField{Name: "doc", CollectionId: docs.Id, MaxSelect: 1, CascadeDelete: true})
	mustSave(t, app, pages)

	w.seed(t, core.CollectionNameDataMap, map[string]any{
		"collection": "app_docs", "treatment": core.DataMapTreatmentErase, "subjectPaths": []string{"owner"},
	})

	doc := w.seed(t, "app_docs", map[string]any{"owner": u.Id})
	page := w.seed(t, "app_pages", map[string]any{"doc": doc.Id})

	if _, err := core.PlaceLegalHold(app, w.ctx, w.su, core.LegalHoldInput{
		Scope: core.LegalHoldScopeRecord, Collection: "app_pages", RecordId: page.Id, Reason: "a test",
	}); err != nil {
		t.Fatal(err)
	}

	if held, err := core.IsRecordLegallyHeld(app, page); err != nil || !held {
		t.Fatalf("the page is not under the hold: %v", err)
	}

	req, res := w.erase(t, u)
	if req.GetString("state") != core.DataRequestStatePartial || !core.IsErasedAccount(w.fresh(t, u)) {
		t.Errorf("state %q, error %q, result %+v", req.GetString("state"), req.GetString("error"), res)
	}
}

// An anonymized row loses its listed fields. With none listed nothing is
// guessed: the row is kept and reported.
func TestErasureAnonymizesOnlyListedFields(t *testing.T) {
	w := newErWorld(t)
	app := w.app()
	u := w.fresh(t, w.users["yan"])

	ids := map[string]string{}
	for name, fields := range map[string][]string{"app_notes": {"note"}, "app_memos": nil} {
		col := core.NewBaseCollection(name)
		col.Fields.Add(&core.TextField{Name: "owner"}, &core.TextField{Name: "note"})
		mustSave(t, app, col)

		w.seed(t, core.CollectionNameDataMap, map[string]any{
			"collection": name, "treatment": core.DataMapTreatmentAnonymize,
			"subjectPaths": []string{"owner"}, "personalFields": fields,
		})
		ids[name] = w.seed(t, name, map[string]any{"owner": u.Id, "note": "about the person"}).Id
	}

	req := w.finish(t, w.request(t, u, zero()).Id)
	res := erResult(t, req)

	note := func(name string) string {
		t.Helper()

		r, err := app.FindRecordById(name, ids[name])
		if err != nil {
			t.Fatal(err)
		}

		return r.GetString("note")
	}
	if note("app_notes") != "" || res.Anonymized["app_notes"] != 1 {
		t.Errorf("note %q, result %+v", note("app_notes"), res)
	}
	if note("app_memos") == "" || res.Anonymized["app_memos"] != 0 {
		t.Errorf("a field nobody listed was emptied: %+v", res)
	}

	var reported bool
	for _, kept := range res.Retained {
		if kept.Collection == "app_memos" {
			reported = kept.Code == "no_fields" && kept.Count == 1
		}
	}
	if !reported {
		t.Errorf("the kept row is not reported: %+v", res.Retained)
	}
}
