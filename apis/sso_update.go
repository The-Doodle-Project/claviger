package apis

import (
	"net/http"

	"github.com/doodlemania2/claviger/core"
	"github.com/doodlemania2/claviger/sso"
)

// Fork-local (Claviger #92): changing a single sign-on connection.

func ssoConnectionsUpdate(e *core.RequestEvent) error {
	org, actor, err := ssoManager(e)
	if err != nil {
		return err
	}

	rec, err := ssoFindConnection(e, org)
	if err != nil {
		return err
	}

	var body ssoConnectionBody
	if err := e.BindBody(&body); err != nil {
		return e.BadRequestError("Failed to read the request data.", err)
	}

	if body.Type != nil && *body.Type != rec.GetString("type") {
		return e.BadRequestError("The type of a connection cannot change.", nil)
	}

	before, err := ssoStored(e.App, rec.Fresh())
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	if err := body.apply(e, rec); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	if err := ssoSaveChange(e, actor, before, rec, body.ClientSecret); err != nil {
		return err
	}

	return e.JSON(http.StatusOK, ssoConnectionJSON(e.App, rec))
}

// ssoStored loads the connection as it is stored. A secret that no longer opens
// (another key) is left out: it can still be replaced.
func ssoStored(app core.App, rec *core.Record) (*sso.Connection, error) {
	c, err := sso.LoadConnection(app, rec)
	if err != nil {
		rec.Set("clientSecret", "")

		return sso.LoadConnection(app, rec)
	}

	return c, nil
}

// ssoSaveChange checks and saves a change of the connection, and with a new
// provider removes the links to the previous one, all in one transaction: a
// domain or a person added meanwhile must not slip past the owner check.
func ssoSaveChange(e *core.RequestEvent, actor *core.OrgActor, before *sso.Connection, rec *core.Record, secret *string) error {
	original := e.App
	defer func() { e.App = original }()

	return original.RunInTransaction(func(txApp core.App) error {
		e.App = txApp

		replaced, err := ssoCheckProviderChange(e, actor, before, rec, secret)
		if err != nil {
			return err
		}

		if replaced {
			if err := sso.DropLinks(txApp, auditContext(e), rec.Id); err != nil {
				return e.InternalServerError("Failed to remove the links to the previous identity provider.", err)
			}
		}

		return ssoSave(e, rec)
	})
}

// ssoCheckProviderChange decides whether the actor may turn the connection
// before into rec, and reports whether its identity provider is another one now.
//
// Whoever says which provider a connection trusts says who its people are, the
// owner included. So once the connection speaks for a domain, or people are
// linked to it, that takes an owner.
func ssoCheckProviderChange(e *core.RequestEvent, actor *core.OrgActor, before *sso.Connection, rec *core.Record, secret *string) (bool, error) {
	after, err := sso.LoadConnection(e.App, rec)
	if err != nil {
		return false, e.BadRequestError(err.Error(), nil)
	}

	if sso.SameTrust(before, after) {
		return false, nil
	}

	if !actor.IsOwner() {
		used, err := sso.InUse(e.App, before)
		if err != nil {
			return false, e.InternalServerError("", err)
		}

		if used {
			return false, e.ForbiddenError("Only an owner changes the identity provider of a connection that has domains or people.", nil)
		}
	}

	replaced := sso.ProviderReplaced(before, after)

	// the stored secret belongs to the previous provider: never send it to another
	if replaced && before.ClientSecret != "" && (secret == nil || *secret == "") {
		return false, e.BadRequestError("Enter the client secret of the new identity provider.", nil)
	}

	return replaced, nil
}
