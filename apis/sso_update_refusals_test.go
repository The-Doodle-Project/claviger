package apis_test

import (
	"net/http"
	"testing"

	"github.com/doodlemania2/claviger/core"
	"github.com/doodlemania2/claviger/sso"
)

// A change of a connection that cannot be judged or done changes nothing.
func TestSSOConnectionUpdateRefusals(t *testing.T) {
	e := newSSOEnv(t)
	connID, _ := e.setupConnection(ssoSetup{Enabled: true, JIT: true, Verified: true})
	url := "/api/orgs/" + orgP1 + "/sso/connections/" + connID

	stored := func() *sso.Connection {
		t.Helper()

		c, err := sso.FindConnection(e.app, connID)
		orgMust(t, err)

		return c
	}
	before := stored()

	for name, c := range map[string]struct {
		url, body string
		code      int
	}{
		"no such connection": {"/api/orgs/" + orgP1 + "/sso/connections/missing", `{"name":"x"}`, http.StatusNotFound},
		"no such org":        {"/api/orgs/missing/sso/connections/" + connID, `{"name":"x"}`, http.StatusNotFound},
		"not json":           {url, `{"name":`, http.StatusBadRequest},
		"another type":       {url, `{"type":"saml"}`, http.StatusBadRequest},
		"a bad value":        {url, `{"issuer":"not a url"}`, http.StatusBadRequest},
	} {
		if rec := e.admin(http.MethodPatch, c.url, c.body); rec.Code != c.code {
			t.Errorf("%s: expected %d, got %d %s", name, c.code, rec.Code, rec.Body.String())
		}
	}

	if after := stored(); after.Issuer != before.Issuer || after.ClientID != before.ClientID {
		t.Errorf("the connection changed: %+v", after)
	}

	// a failed save keeps the links to the provider it still trusts
	if back := e.signIn(e.browser(), connID, idClaims("ann", "ann@"+ssoDomain, true, nil)); back.Query().Get("sso_code") == "" {
		t.Fatalf("expected a sign-in: %s", back)
	}
	e.app.OnRecordUpdate(core.CollectionNameSSOConnections).BindFunc(func(*core.RecordEvent) error {
		return http.ErrHandlerTimeout
	})
	rec := e.admin(http.MethodPatch, url, `{"issuer":"https://idp.elsewhere.example","clientSecret":"new"}`)
	if rec.Code < http.StatusBadRequest {
		t.Errorf("a failed save answered %d", rec.Code)
	}
	rows, err := e.app.FindRecordsByFilter(core.CollectionNameExternalAuths, "provider='"+sso.ExternalAuthProvider(connID)+"'", "", 0, 0)
	orgMust(t, err)
	if len(rows) != 1 || stored().Issuer != before.Issuer {
		t.Errorf("%d links, issuer %s", len(rows), stored().Issuer)
	}
}
