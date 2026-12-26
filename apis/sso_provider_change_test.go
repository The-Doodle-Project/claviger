package apis_test

import (
	"net/http"
	"testing"

	"github.com/doodlemania2/claviger/core"
	"github.com/doodlemania2/claviger/sso"
)

// Who the identity provider of a connection is decides who its people are, so
// once the connection speaks for a domain only an owner changes that.
func TestSSOProviderIsChangedByOwnersOnly(t *testing.T) {
	const other = "https://idp.elsewhere.example"

	links := func(e *ssoEnv, connID string) int {
		rows, err := e.app.FindRecordsByFilter(core.CollectionNameExternalAuths, "provider='"+sso.ExternalAuthProvider(connID)+"'", "", 0, 0)
		orgMust(t, err)

		return len(rows)
	}

	setup := func(t *testing.T) (*ssoEnv, string, string) {
		e := newSSOEnv(t)
		connID, _ := e.setupConnection(ssoSetup{Enabled: true, JIT: true, Verified: true})

		if back := e.signIn(e.browser(), connID, idClaims("ann", "ann@"+ssoDomain, true, nil)); back.Query().Get("sso_code") == "" {
			t.Fatalf("expected a sign-in: %s", back)
		}

		return e, connID, "/api/orgs/" + orgP1 + "/sso/connections/" + connID
	}

	t.Run("an admin", func(t *testing.T) {
		e, connID, url := setup(t)

		for name, body := range map[string]string{
			"issuer":        `{"issuer":"` + other + `","clientSecret":"s"}`,
			"client id":     `{"clientId":"another"}`,
			"client secret": `{"clientSecret":"another"}`,
			"config":        `{"config":{"emailAuthoritative":true}}`,
		} {
			if rec := e.as("bob", http.MethodPatch, url, body); rec.Code != http.StatusForbidden {
				t.Errorf("%s: expected 403, got %d %s", name, rec.Code, rec.Body.String())
			}
		}

		conn, err := sso.FindConnection(e.app, connID)
		orgMust(t, err)

		if conn.Issuer != e.idp.srv.URL || conn.ClientID != ssoClientID || conn.ClientSecret != ssoClientSecret || links(e, connID) != 1 {
			t.Errorf("the connection changed: %+v", conn)
		}

		// everything else, and values that stay the same, are still theirs
		e.must(e.as("bob", http.MethodPatch, url, `{"name":"Renamed","enabled":false,"defaultRole":"member","issuer":"`+e.idp.srv.URL+`","clientId":"`+ssoClientID+`"}`), 200)
	})

	t.Run("an admin, with only a claim to a domain", func(t *testing.T) {
		e := newSSOEnv(t)
		connID, _ := e.setupConnection(ssoSetup{Enabled: true})
		url := "/api/orgs/" + orgP1 + "/sso/connections/" + connID

		if rec := e.as("bob", http.MethodPatch, url, `{"issuer":"`+other+`","clientSecret":"s"}`); rec.Code != http.StatusForbidden {
			t.Errorf("expected 403, got %d %s", rec.Code, rec.Body.String())
		}

		// an option that is off says the same as one that is not there
		e.must(e.as("bob", http.MethodPatch, url, `{"name":"Renamed","config":{"emailAuthoritative":false}}`), 200)
	})

	t.Run("an admin who is still setting it up", func(t *testing.T) {
		e := newSSOEnv(t)
		conn := e.must(e.as("bob", http.MethodPost, "/api/orgs/"+orgP1+"/sso/connections",
			`{"name":"New","issuer":"`+e.idp.srv.URL+`","clientId":"a","clientSecret":"b"}`), 200)

		e.must(e.as("bob", http.MethodPatch, "/api/orgs/"+orgP1+"/sso/connections/"+conn["id"].(string),
			`{"issuer":"`+other+`","clientSecret":"c"}`), 200)
	})

	t.Run("an owner", func(t *testing.T) {
		e, connID, url := setup(t)

		// the stored secret belongs to the old provider and is not sent to a new one
		if rec := e.admin(http.MethodPatch, url, `{"issuer":"`+other+`"}`); rec.Code != http.StatusBadRequest {
			t.Errorf("without the new secret: expected 400, got %d %s", rec.Code, rec.Body.String())
		}

		if links(e, connID) != 1 {
			t.Fatal("a refused change dropped the links")
		}

		// the ids of the old provider mean nothing at the new one
		e.must(e.admin(http.MethodPatch, url, `{"issuer":"`+other+`","clientSecret":"new"}`), 200)

		if n := links(e, connID); n != 0 {
			t.Errorf("%d links to the old provider are left", n)
		}
	})
}
