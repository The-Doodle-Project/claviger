package core

import "context"

// scimVouchesFor reports whether the word of the organization's directory is
// enough for email: only at a domain the organization has proved it controls.
// SCIM itself proves nothing about a mailbox.
func scimVouchesFor(app App, org *Record, email string) bool {
	return OrgHoldsSSODomain(app, org.Id, SSOEmailDomain(email))
}

// scimCreateAccount creates the account SCIM provisions for an email that has
// no account yet (inside the SCIMCreateUser transaction). It is verified only
// when the organization holds the domain of the email.
func scimCreateAccount(txApp App, ctx context.Context, org *Record, col *Collection, email string, a SCIMUserAttrs) (*Record, error) {
	user := NewRecord(col)
	user.SetEmail(email)
	user.SetRandomPassword()
	user.SetVerified(scimVouchesFor(txApp, org, email))

	if scimNameField(col) {
		if n := a.name(); n != "" {
			user.Set("name", n)
		}
	}

	if err := txApp.WithContext(ctx).Save(user); err != nil {
		if existsAfterConflict(txApp, col, email) {
			return nil, scimErr(409, "uniqueness", "An account with that email already exists.")
		}

		return nil, scimErr(400, "invalidValue", err.Error())
	}

	return user, nil
}
