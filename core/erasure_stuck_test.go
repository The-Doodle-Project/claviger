package core_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/doodlemania2/claviger/core"
)

// stuckMails returns the superuser notices about erasures that did not finish.
func (w *erWorld) stuckMails() []string {
	var bodies []string

	for _, m := range w.f.app.TestMailer.Messages() {
		if strings.Contains(m.Subject, "account deletion did not finish") {
			bodies = append(bodies, m.HTML)
		}
	}

	return bodies
}

func superuserCount(t *testing.T, app core.App) int {
	t.Helper()

	all, err := app.FindAllRecords(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}

	return len(all)
}

func TestErasureThatStaysRunningIsReportedOnce(t *testing.T) {
	w := newErWorld(t)
	app := w.app()
	gwen := w.users["gwen"]

	days := 14
	req := w.request(t, gwen, &days)

	run := func(due time.Duration) []string {
		t.Helper()

		// a step that hangs: the request stays "running" and never gives up
		_, err := app.NonconcurrentDB().Update(core.CollectionNameDataRequests, dbx.Params{
			"state":      core.DataRequestStateRunning,
			"graceUntil": time.Now().Add(-due).UTC().Format("2006-01-02 15:04:05.000Z"),
		}, dbx.HashExp{"id": req.Id}).Execute()
		if err != nil {
			t.Fatal(err)
		}

		for _, job := range app.Cron().Jobs() {
			if job.Id() == "__clvErasureJob__" {
				job.Run()
			}
		}

		return w.stuckMails()
	}

	if got := run(time.Hour); len(got) != 0 {
		t.Fatalf("an hour is not stuck yet: %d notices", len(got))
	}

	got := run(3 * time.Hour)
	if len(got) != superuserCount(t, app) {
		t.Fatalf("expected one notice for each superuser, got %d", len(got))
	}

	if !strings.Contains(got[0], req.Id) || strings.Contains(got[0], gwen.Email()) {
		t.Errorf("the notice names the request and nobody: %s", got[0])
	}

	if again := run(4 * time.Hour); len(again) != len(got) {
		t.Errorf("the notice was repeated: %d", len(again))
	}
}

// A replay row has no waiting period, and a mail server that is down must not
// stop the job.
func TestErasureStuckReportSurvivesAMailFailure(t *testing.T) {
	w := newErWorld(t)
	app := w.app()

	tried := 0
	app.OnMailerSend().BindFunc(func(*core.MailerEvent) error {
		tried++

		return errors.New("the mail server is down")
	})

	days := 14
	req := w.request(t, w.users["gwen"], &days)
	tried = 0

	_, err := app.NonconcurrentDB().Update(core.CollectionNameDataRequests, dbx.Params{
		"state":      core.DataRequestStateRunning,
		"graceUntil": "",
		"created":    time.Now().Add(-3 * time.Hour).UTC().Format("2006-01-02 15:04:05.000Z"),
	}, dbx.HashExp{"id": req.Id}).Execute()
	if err != nil {
		t.Fatal(err)
	}

	for _, job := range app.Cron().Jobs() {
		if job.Id() == "__clvErasureJob__" {
			job.Run()
		}
	}

	if tried != superuserCount(t, app) {
		t.Errorf("expected one try for each superuser, got %d", tried)
	}
}

func TestErasureThatGivesUpTellsTheSuperusers(t *testing.T) {
	w := newErWorld(t)
	app := w.app()
	gwen := w.users["gwen"]

	core.SetErasureStepHook(func(_ *core.Record, step string) error {
		if step == "lock" {
			return errors.New("the disk is full near " + gwen.Email())
		}

		return nil
	})
	defer core.SetErasureStepHook(nil)

	days := 0
	req := w.request(t, gwen, &days)

	if done := w.finish(t, req.Id); done.GetString("state") != core.DataRequestStateFailed {
		t.Fatalf("state %s", done.GetString("state"))
	}

	// the job that the request started may still be sending
	deadline := time.Now().Add(10 * time.Second)
	for len(w.stuckMails()) < superuserCount(t, app) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	got := w.stuckMails()
	if len(got) != superuserCount(t, app) {
		t.Fatalf("expected one notice for each superuser, got %d", len(got))
	}

	if !strings.Contains(got[0], req.Id) || strings.Contains(got[0], gwen.Email()) {
		t.Errorf("the notice names the request and nobody: %s", got[0])
	}
}
