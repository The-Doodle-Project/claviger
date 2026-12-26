package core

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/doodlemania2/claviger/tools/dbutils"
)

// Fork-local (Claviger #83): the account row that stays behind after an erasure.

// blankAccountFields empties every field of an auth record that is not one of
// the system fields: the phone number, a birth date, whatever the app keeps
// there. It does not ask the data map, because a field that is missing there
// would stay in clear while the person is told that they were erased.
//
// Under a unique index that counts empty values a text gets a value of its own
// instead. A unique index with no text in it leaves nothing to tell two erased
// accounts apart: its fields are kept, and their names returned.
func blankAccountFields(account *Record) (kept []string) {
	col := account.Collection()
	own, keep := uniqueAccountFields(col)

	for _, f := range col.Fields {
		name := f.GetName()
		if f.GetSystem() || f.Type() == FieldTypeAutodate || name == "username" {
			continue
		}

		if keep[name] {
			kept = append(kept, name)

			continue
		}

		switch f.(type) {
		case *FileField, *RelationField, *SelectField:
			account.Set(name, []string{})
		case *BoolField:
			account.Set(name, false)
		case *NumberField:
			account.Set(name, 0)
		default:
			account.Set(name, "")

			if own[name] {
				account.Set(name, "erased-"+account.Id)
			}
		}
	}

	return kept
}

// uniqueAccountFields sorts the fields that the unique indexes of the
// collection name: own are the texts that need a value of their own, keep the
// fields that cannot be emptied.
func uniqueAccountFields(col *Collection) (own, keep map[string]bool) {
	own, keep = map[string]bool{}, map[string]bool{}

	for _, raw := range col.Indexes {
		idx := dbutils.ParseIndex(raw)
		if !idx.Unique {
			continue
		}

		texts, others, apart := accountFieldsOfIndex(col, idx)
		if apart {
			continue
		}

		for _, name := range texts {
			own[name] = true
		}

		if len(texts) == 0 {
			for _, name := range others {
				keep[name] = true
			}
		}
	}

	return own, keep
}

// accountFieldsOfIndex lists the fields a unique index names. apart: the erasure
// gives the index a unique value anyway, or it does not count the empty ones.
func accountFieldsOfIndex(col *Collection, idx dbutils.Index) (texts, others []string, apart bool) {
	for _, f := range col.Fields {
		name := f.GetName()
		if !indexNames(idx, name) {
			continue
		}

		if slices.Contains([]string{FieldNameId, FieldNameEmail, FieldNameTokenKey, "username"}, name) || countsNoEmpty(idx.Where, name) {
			apart = true
		}

		switch f.(type) {
		case *TextField, *EmailField, *URLField, *EditorField:
			texts = append(texts, name)
		default:
			others = append(others, name)
		}
	}

	return texts, others, apart
}

func indexNames(idx dbutils.Index, field string) bool {
	return slices.ContainsFunc(idx.Columns, func(c dbutils.IndexColumn) bool { return mentions(c.Name, field) })
}

func mentions(sql, field string) bool {
	return regexp.MustCompile(`(^|\W)` + regexp.QuoteMeta(field) + `(\W|$)`).MatchString(sql)
}

// countsNoEmpty reports whether the WHERE of an index leaves out the rows in
// which the field is empty. When in doubt it says no: a value of
// its own fits every index.
func countsNoEmpty(where, field string) bool {
	if mentions(strings.ToLower(where), "or") {
		return false
	}

	return regexp.MustCompile(`(^|\W)` + regexp.QuoteMeta(field) + "[`\"\\]\\s]*(!=|<>|>)\\s*(''|0(\\s|\\)|$))").MatchString(where)
}

// hasErasedBan tells an erased account from one that only has such an address.
func hasErasedBan(app App, r *Record) (bool, error) {
	bans, err := app.FindAllRecords(CollectionNameBans, dbx.HashExp{
		"collectionRef": r.Collection().Id, "recordRef": r.Id, "reason": BanReasonErased,
	})

	return len(bans) > 0, err
}

// BlankErasedAccounts empties what an earlier version left on the accounts it
// erased. It runs at every start and changes nothing the second time.
func BlankErasedAccounts(app App) error {
	if !ErasureAvailable(app) {
		return nil
	}

	cols, err := app.FindAllCollections(CollectionTypeAuth)
	if err != nil {
		return err
	}

	// no audit entries: they would hold the values
	ctx := context.WithValue(context.Background(), auditSuppressCtxKey{}, true)

	var failed []error

	for _, col := range cols {
		var rows []*Record

		err := app.RecordQuery(col).AndWhere(dbx.NewExp("[[email]] LIKE 'erased-%@invalid'")).All(&rows)
		if err != nil {
			failed = append(failed, err)

			continue
		}

		for _, r := range rows {
			failed = append(failed, blankErasedAccount(app.WithContext(ctx), r))
		}
	}

	return rowErrors(slices.DeleteFunc(failed, func(err error) bool { return err == nil }))
}

func blankErasedAccount(app App, r *Record) error {
	if !IsErasedAccount(r) {
		return nil
	}

	if erased, err := hasErasedBan(app, r); err != nil || !erased {
		return err
	}

	before := fmt.Sprint(accountFieldValues(r))
	blankAccountFields(r)

	if fmt.Sprint(accountFieldValues(r)) == before {
		return nil
	}

	if held, err := IsRecordLegallyHeld(app, r); err != nil || held {
		return err
	}

	if err := app.SaveNoValidate(r); err != nil {
		return rowError(r.Collection(), r, err)
	}

	return nil
}

func accountFieldValues(r *Record) []string {
	var out []string

	for _, f := range r.Collection().Fields {
		if !f.GetSystem() && f.Type() != FieldTypeAutodate {
			out = append(out, f.GetName()+"="+strings.TrimSpace(r.GetString(f.GetName())))
		}
	}

	return out
}
