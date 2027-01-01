package apis

import (
	"errors"
	"sync"
	"time"

	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"github.com/doodlemania2/claviger/core"
	"github.com/doodlemania2/claviger/tools/security"
)

// Wrong-guess budgets of the proofs that guard a credential change: the TOTP
// or backup code of a passkey reset and of the second step of a sign-in, and
// the password and TOTP code of a passkey enrolment. They are keyed by the ACCOUNT (the record id), not by the
// client address (checkRateLimit's key), because an attacker with many
// addresses would otherwise get a budget per address against a 6-digit code.
// A second budget per client address, across accounts, stops one address
// spraying many accounts. It is a flood guard, not the guess limit: every
// account behind one shared address (a NAT) draws on it, so it is generous.
//
// A second, longer budget per account bounds the guesses of somebody who waits
// out the short one. It is keyed to the account's tokenKey as well, so a new
// password (which the guesser does not know) starts it again.
//
// A slot is reserved before the value is checked, so a burst cannot overshoot,
// and given back when the value was right or could not be checked: honest use
// spends nothing. An empty
// or missing value never reaches here (the caller answers "required").
const (
	proofWrongPerAccount = 5
	proofWrongPerAddress = 100
	proofWindow          = 180 * time.Second
	proofWrongPerDay     = 50
	proofDay             = 24 * time.Hour

	proofStoreKeyPrefix = "__clvProofAttempts__"
)

type proofLimits struct {
	mu        sync.Mutex
	cleaned   time.Time
	perRecord *FixedWindowLimiter
	perIP     *FixedWindowLimiter
	perDay    *FixedWindowLimiter
}

func proofLimitsFor(app core.App, flow string) *proofLimits {
	// the callback must not touch the app store (the limiters do), so they are built below
	pl := app.Store().GetOrSet(proofStoreKeyPrefix+flow, func() any {
		return &proofLimits{cleaned: time.Now()}
	}).(*proofLimits)

	pl.mu.Lock()
	defer pl.mu.Unlock()

	if pl.perRecord == nil {
		pl.perRecord = NewFixedWindowLimiter(app, "proof:totp:password:"+flow+":account", proofWrongPerAccount, proofWindow)
		pl.perIP = NewFixedWindowLimiter(app, "proof:totp:password:"+flow+":address", proofWrongPerAddress, proofWindow)
		pl.perDay = NewFixedWindowLimiter(app, "proof:totp:password:"+flow+":day", proofWrongPerDay, proofDay)
	}

	if time.Since(pl.cleaned) >= time.Minute {
		pl.cleaned = time.Now()
		pl.perRecord.Clean()
		pl.perIP.Clean()
		pl.perDay.Clean()
	}

	return pl
}

// proofAttempt is one reserved wrong-guess slot.
type proofAttempt struct {
	pl     *proofLimits
	record string
	day    string
	ip     string
}

// reserveProofAttempt takes a wrong-guess slot of the account and of the
// client address for the flow, or answers 429. Call it with a non-empty value,
// before checking it, and call right() when the value was right.
func reserveProofAttempt(e *core.RequestEvent, flow string, record *core.Record) (*proofAttempt, error) {
	pl := proofLimitsFor(e.App, flow)
	a := &proofAttempt{pl: pl, record: record.Id, day: record.Id + ":" + security.SHA256(record.TokenKey()), ip: e.RealIP()}

	if ok, _ := pl.perRecord.Allow(a.record); !ok {
		return nil, e.TooManyRequestsError("Too many attempts, please try again later.", errors.New("proof attempts spent for the account"))
	}

	if ok, _ := pl.perDay.Allow(a.day); !ok {
		pl.perRecord.Refund(a.record)
		e.App.Logger().Warn("The account's daily budget of wrong second factor codes is spent",
			"flow", flow, "collection", record.Collection().Name, "recordId", record.Id)

		return nil, e.TooManyRequestsError("Too many attempts, please try again later.", errors.New("proof attempts spent for the account today"))
	}

	if a.ip != "" {
		if ok, _ := pl.perIP.Allow(a.ip); !ok {
			pl.perRecord.Refund(a.record)
			pl.perDay.Refund(a.day)

			return nil, e.TooManyRequestsError("Too many attempts, please try again later.", errors.New("proof attempts spent for the address"))
		}
	}

	return a, nil
}

// right gives the slot back: the value was correct, or could not be checked.
func (a *proofAttempt) right() {
	a.pl.perRecord.Refund(a.record)
	a.pl.perDay.Refund(a.day)

	if a.ip != "" {
		a.pl.perIP.Refund(a.ip)
	}
}

// checkSignInCode checks the second factor of a sign-in. Wrong codes also count
// per account, from whatever address they come.
func checkSignInCode(e *core.RequestEvent, record *core.Record, t *core.TOTP, code string) error {
	attempt, err := reserveProofAttempt(e, "signin", record)
	if err != nil {
		return err
	}

	ok, err := verifySecondFactor(auditContextAs(e, record), e.App, t, code, true)
	if err != nil {
		attempt.right()

		return e.InternalServerError("Failed to verify the code.", err)
	}
	if !ok {
		return e.BadRequestError("Invalid code.", errors.New("invalid TOTP or backup code"))
	}

	attempt.right()

	return nil
}

// checkManageCode checks the code a signed-in person gives to change their
// second factor. Wrong codes count per account, like those of a sign-in.
func checkManageCode(e *core.RequestEvent, t *core.TOTP, code string, allowBackup bool) error {
	attempt, err := reserveProofAttempt(e, "manage", e.Auth)
	if err != nil {
		return err
	}

	ok, err := verifySecondFactor(auditContext(e), e.App, t, code, allowBackup)
	if err != nil {
		attempt.right()

		return e.InternalServerError("Failed to verify the code.", err)
	}
	if !ok {
		return e.BadRequestError("Invalid code.", validation.Errors{
			"code": validation.NewError("validation_invalid_totp", "Invalid or expired code."),
		})
	}

	attempt.right()

	return nil
}
