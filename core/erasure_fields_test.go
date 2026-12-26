package core_test

import (
	"strings"
	"testing"

	"github.com/doodlemania2/claviger/core"
)

// The account row that stays behind holds nothing an app stored about the
// person, whichever auth collection it is in and whether or not somebody wrote
// a data map entry for it.
func TestErasureLeavesNoFieldOfTheAccount(t *testing.T) {
	addFields := func(t *testing.T, w *erWorld, col *core.Collection) {
		t.Helper()

		for _, name := range []string{"phone", "birthday", "code"} {
			if col.Fields.GetByName(name) == nil {
				col.Fields.Add(&core.TextField{Name: name})
			}
		}
		if col.Fields.GetByName("name") == nil {
			col.Fields.Add(&core.TextField{Name: "name"})
		}
		col.Fields.Add(&core.BoolField{Name: "phoneVerified"})
		col.AddIndex("idx_"+col.Name+"_phone", true, "phone", "phone != ''")
		// a plain unique index: two erased accounts must not collide in it
		if col.IsNew() {
			col.AddIndex("idx_"+col.Name+"_code", true, "code", "")
		}
		mustSave(t, w.app(), col)
	}

	fill := func(t *testing.T, w *erWorld, r *core.Record, n string) {
		t.Helper()

		r.Set("name", "Person "+n)
		r.Set("phone", "+1469555010"+n)
		r.Set("phoneVerified", true)
		r.Set("birthday", "1980-01-0"+n)
		r.Set("code", "code-"+n)
		if err := w.app().SaveNoValidate(r); err != nil {
			t.Fatal(err)
		}
		if stored := w.fresh(t, r); stored.GetString("phone") == "" || !stored.GetBool("phoneVerified") || stored.GetString("code") == "" {
			t.Fatal("the fields were not stored, the test would prove nothing")
		}
	}

	check := func(t *testing.T, w *erWorld, r *core.Record, n string) {
		t.Helper()

		req, res := w.erase(t, r)
		if req.GetString("state") != core.DataRequestStateDone {
			t.Fatalf("state %s, result %+v", req.GetString("state"), res)
		}

		got := w.fresh(t, r)
		for _, name := range []string{"name", "phone", "birthday"} {
			if v := got.GetString(name); v != "" {
				t.Errorf("%s of person %s is still %q", name, n, v)
			}
		}
		if got.GetBool("phoneVerified") {
			t.Error("the phone is still marked verified")
		}
		if v := got.GetString("code"); v == "code-"+n {
			t.Errorf("code of person %s is still %q", n, v)
		}
	}

	t.Run("the default collection", func(t *testing.T) {
		w := newErWorld(t)
		col, err := w.app().FindCollectionByNameOrId("users")
		if err != nil {
			t.Fatal(err)
		}
		addFields(t, w, col)

		// by name: the seeded record still has the collection without the new fields
		yan, err := w.app().FindRecordById("users", w.users["yan"].Id)
		if err != nil {
			t.Fatal(err)
		}
		fill(t, w, yan, "1")
		check(t, w, yan, "1")
	})

	t.Run("a collection of an app, without a data map entry", func(t *testing.T) {
		w := newErWorld(t)
		col := core.NewAuthCollection("app_people")
		addFields(t, w, col)

		for _, n := range []string{"1", "2"} {
			r := core.NewRecord(col)
			r.SetEmail("person" + n + "@example.com")
			r.SetPassword("1234567890")
			r.SetVerified(true)
			fill(t, w, r, n)
			check(t, w, r, n)
		}
	})
}

// what an operator can do on a version without the rule above
func TestErasureBlanksTheFieldsOfAnAppsDataMapEntry(t *testing.T) {
	w := newErWorld(t)

	col := core.NewAuthCollection("app_people")
	col.Fields.Add(&core.TextField{Name: "name"})
	mustSave(t, w.app(), col)

	w.seed(t, core.CollectionNameDataMap, map[string]any{
		"collection": "app_people", "treatment": core.DataMapTreatmentAnonymize,
		"subjectPaths": []string{"id"}, "personalFields": []string{"email", "name"},
	})

	r := core.NewRecord(col)
	r.SetEmail("person@example.com")
	r.SetPassword("1234567890")
	r.SetVerified(true)
	r.Set("name", "Person")
	mustSave(t, w.app(), r)

	req, res := w.erase(t, r)
	if req.GetString("state") != core.DataRequestStateDone {
		t.Fatalf("state %s, result %+v", req.GetString("state"), res)
	}

	if v := w.fresh(t, r).GetString("name"); v != "" {
		t.Errorf("name is still %q", v)
	}
}

// Two erased accounts never collide in a unique index, whatever its shape.
func TestErasureOfAccountsUnderUniqueIndexes(t *testing.T) {
	w := newErWorld(t)
	app := w.app()

	col := core.NewAuthCollection("app_people")
	col.Fields.Add(
		&core.TextField{Name: "tenant"}, &core.NumberField{Name: "seat"}, &core.TextField{Name: "nick"},
		&core.NumberField{Name: "badge"}, &core.TextField{Name: "phone"},
		&core.TextField{Name: "card"},
	)
	col.AddIndex("idx_people_card", true, "card", "card IS NOT NULL")
	col.AddIndex("idx_people_seat", true, "tenant, seat", "")
	col.AddIndex("idx_people_nick", true, "lower(nick)", "")
	col.AddIndex("idx_people_badge", true, "badge", "")
	col.AddIndex("idx_people_phone", true, "phone", "phone != ''")
	mustSave(t, app, col)

	for i, n := range []string{"1", "2"} {
		r := core.NewRecord(col)
		r.SetEmail("person" + n + "@example.com")
		r.SetPassword("1234567890")
		r.Set("tenant", "north")
		r.Set("seat", i+1)
		r.Set("nick", "Nick"+n)
		r.Set("badge", 700+i)
		r.Set("card", "card-"+n)
		r.Set("phone", "+1469555010"+n)
		mustSave(t, app, r)

		req, res := w.erase(t, r)
		if req.GetString("state") != core.DataRequestStatePartial {
			t.Fatalf("person %s: state %q, error %q", n, req.GetString("state"), req.GetString("error"))
		}

		got := w.fresh(t, r)
		if got.GetString("tenant") == "north" || got.GetInt("seat") != 0 || got.GetString("nick") == "Nick"+n || got.GetString("card") == "card-"+n || got.GetString("phone") != "" {
			t.Errorf("person %s: something is left: %v", n, got.FieldsData())
		}

		// a number alone cannot be told apart once empty: it stays, and is listed
		listed := false
		for _, k := range res.Retained {
			listed = listed || k.Code == "unique_field" && strings.Contains(k.Reason, "badge")
		}

		if got.GetInt("badge") != 700+i || !listed {
			t.Errorf("person %s: badge %d, retained %+v", n, got.GetInt("badge"), res.Retained)
		}
	}
}

// what an earlier version left on an erased account goes at the next start
func TestBlankErasedAccounts(t *testing.T) {
	w := newErWorld(t)
	app := w.app()

	col := core.NewAuthCollection("app_people")
	col.Fields.Add(&core.TextField{Name: "name"}, &core.TextField{Name: "phone"})
	mustSave(t, app, col)

	add := func(email string) *core.Record {
		r := core.NewRecord(col)
		r.SetEmail(email)
		r.SetPassword("1234567890")
		r.Set("name", "Person")
		r.Set("phone", "+14695550101")
		mustSave(t, app, r)

		return r
	}

	stub, live, lookalike := add("a@example.com"), add("b@example.com"), add("c@example.com")
	chosen := add("d@example.com") // somebody gave a live account such an address

	stub.SetEmail("erased-" + stub.Id + "@invalid")
	lookalike.SetEmail("erased-" + stub.Id + "x@invalid")

	chosen.SetEmail("erased-" + chosen.Id + "@invalid")

	for _, r := range []*core.Record{stub, lookalike, chosen} {
		if err := app.SaveNoValidate(r); err != nil {
			t.Fatal(err)
		}
	}

	w.seed(t, core.CollectionNameBans, map[string]any{"collectionRef": col.Id, "recordRef": stub.Id, "reason": core.BanReasonErased})
	w.seed(t, core.CollectionNameBans, map[string]any{"collectionRef": col.Id, "recordRef": chosen.Id, "reason": "spam"})

	audits := w.count(t, core.CollectionNameAuditLog, "")

	for range 2 {
		if err := core.BlankErasedAccounts(app); err != nil {
			t.Fatal(err)
		}
	}

	if got := w.fresh(t, stub); got.GetString("name") != "" || got.GetString("phone") != "" {
		t.Errorf("the erased account still holds %v", got.FieldsData())
	}

	for _, r := range []*core.Record{live, lookalike, chosen} {
		if got := w.fresh(t, r); got.GetString("name") != "Person" || got.GetString("phone") == "" {
			t.Errorf("another account was emptied: %v", got.FieldsData())
		}
	}

	if n := w.count(t, core.CollectionNameAuditLog, ""); n != audits {
		t.Errorf("%d audit entries hold what was removed", n-audits)
	}
}
