package core

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
)

// Fork-local (Claviger #88): the rows of one data map collection, and what a
// step reports about those it could not change.

func (rc *erasureRun) eraseRows(col *Collection, rows []*Record) error {
	res := rc.result()

	var failed []error

	for _, r := range rows {
		// the stored row: it may be gone already (a cascade, or a first run)
		fresh, err := rc.app.FindRecordById(col, r.Id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}

		if err != nil {
			failed = append(failed, rowError(col, r, err))

			continue
		}

		rc.touch(col.Name, r.Id)

		if err := rc.app.WithContext(rc.ctx).Delete(fresh); err != nil {
			// a row that would go with it is under a hold: no retry changes that
			if errors.Is(err, ErrLegallyHeld) {
				res.retain(ErasureRetained{Collection: col.Name, Count: 1, Code: "legal_hold",
					Reason: "A record that depends on it is kept under a legal hold.", Ids: []string{r.Id}})

				continue
			}

			failed = append(failed, rowError(col, r, err))

			continue
		}

		res.Erased[col.Name]++
	}

	return rowErrors(failed)
}

// rowError names a row that could not be erased or changed. A step collects
// these, goes on with its other rows and returns them, so that it runs again.
func rowError(col *Collection, r *Record, err error) error {
	return fmt.Errorf("%s %s: %w", col.Name, r.Id, err)
}

const erasureMaxRowErrors = 5

// rowErrors joins the errors of a step: the first few, and how many more.
func rowErrors(failed []error) error {
	if len(failed) > erasureMaxRowErrors {
		failed = append(slices.Clone(failed[:erasureMaxRowErrors]), fmt.Errorf("and %d more rows", len(failed)-erasureMaxRowErrors))
	}

	return errors.Join(failed...)
}

func (rc *erasureRun) anonymizeRows(col *Collection, rows []*Record) error {
	res := rc.result()

	var failed []error

	fields := RetentionAnonymizeFields(rc.app, col)
	if len(fields) == 0 {
		res.retain(ErasureRetained{Collection: col.Name, Count: len(rows), Code: "no_fields",
			Reason: "The data map lists no personal fields for this collection, so nothing could be anonymized. It is kept until an administrator defines them.",
			Ids:    erasureIds(rows)})

		return nil
	}

	for _, r := range rows {
		if retentionAnonymized(r, fields) {
			continue
		}

		rc.touch(col.Name, r.Id)

		if err := retentionApply(rc.ctx, rc.app, r, RetentionActionAnonymize, fields); err != nil {
			failed = append(failed, rowError(col, r, err))

			continue
		}

		res.Anonymized[col.Name]++
	}

	return rowErrors(failed)
}

func cloneRetained(rows []ErasureRetained) []ErasureRetained {
	out := slices.Clone(rows)
	for i := range out {
		out[i].Ids = slices.Clone(out[i].Ids)
	}

	return out
}

// accountIsErased reads the stored account; one that is gone is not a stub.
func (rc *erasureRun) accountIsErased() (bool, error) {
	fresh, err := rc.app.FindRecordById(rc.subj.Collection(), rc.subj.Id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	return err == nil && IsErasedAccount(fresh), err
}

func (rc *erasureRun) keepBanForGood(b *Record) error {
	b.Set("reason", BanReasonErased)
	b.Set("until", nil)
	b.Set("createdBy", "erasure")

	return rc.app.WithContext(rc.ctx).SaveNoValidate(b)
}
