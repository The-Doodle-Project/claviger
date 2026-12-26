package oidc_test

import (
	"testing"

	"github.com/doodlemania2/claviger/core"
)

// While the bans, the sessions or the accounts cannot be read nobody is let
// through, and nothing is ended for good either: the same refresh token works
// once the database answers again.
func TestRefreshWhileTheStateCannotBeRead(t *testing.T) {
	for _, table := range []string{
		core.CollectionNameBans, core.CollectionNameSessions, "users",
		core.CollectionNameOrgs, core.CollectionNameOrgMembers, // of a client that belongs to an organization
	} {
		t.Run(table, func(t *testing.T) {
			e := newEnv(t)
			client := map[string]any{"public": true, "firstParty": true}
			ofOrg := table == core.CollectionNameOrgs || table == core.CollectionNameOrgMembers

			if ofOrg {
				client["org"] = seedOIDCOrgs(t, e).org.Id
			}

			clientID, _ := e.createClient(client)
			tok := e.mustExchange(clientID, "", e.browser().login(clientID, authOpts{}))
			refresh, access := tok["refresh_token"].(string), tok["access_token"].(string)

			rename := func(from, to string) {
				t.Helper()

				if _, err := e.app.NonconcurrentDB().NewQuery("ALTER TABLE {{" + from + "}} RENAME TO {{" + to + "}}").Execute(); err != nil {
					t.Fatal(err)
				}
			}

			rename(table, table+"_away")
			core.InvalidateSessionCache(e.app)

			if status, _ := e.refresh(clientID, "", refresh); status == 200 {
				t.Error("a refresh went through")
			}

			if status, _ := e.userinfo(access); status == 200 {
				t.Error("userinfo answered")
			}

			// the password sign-in does not ask for organizations
			if status, _ := e.browser().json("POST", "/api/collections/users/auth-with-password", map[string]any{"identity": testEmail, "password": testPass}, nil); status == 200 && !ofOrg {
				t.Error("a password sign-in went through")
			}

			rename(table+"_away", table)

			if status, body := e.refresh(clientID, "", refresh); status != 200 {
				t.Errorf("the refresh token is lost: %d %v", status, body)
			}
		})
	}
}
