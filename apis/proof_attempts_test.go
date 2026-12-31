package apis_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/doodlemania2/claviger/apis"
	"github.com/doodlemania2/claviger/core"
	"github.com/doodlemania2/claviger/tests"
)

// Waiting out the short window must not buy unlimited guesses.
func TestProofBudgetAlsoHasADay(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	record, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}

	reserve := func(refundShort bool) error {
		e := &core.RequestEvent{App: app}
		e.Request = httptest.NewRequest(http.MethodPost, "/", nil)
		e.Response = httptest.NewRecorder()

		if err := apis.ReserveProofAttemptForTest(e, "signin", record); err != nil {
			return err
		}
		if refundShort {
			apis.RefundShortProofWindowForTest(app, "signin", record)
		}

		return nil
	}

	for i := range 50 {
		if err := reserve(true); err != nil {
			t.Fatalf("wrong guess %d: %v", i+1, err)
		}
	}

	if reserve(false) == nil {
		t.Fatal("the 51st wrong guess of a day must be refused")
	}

	// a new password is a new budget: whoever guessed no longer knows it
	record.SetPassword("another-password-123")
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}

	if err := reserve(false); err != nil {
		t.Fatalf("after a new password: %v", err)
	}
}
