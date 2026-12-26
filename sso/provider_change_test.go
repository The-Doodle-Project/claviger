package sso

import (
	"testing"

	"github.com/doodlemania2/claviger/core"
)

func TestProviderReplaced(t *testing.T) {
	url := func(u string) map[string]any { return map[string]any{"metadataUrl": u} }
	entity := func(id, cert string) map[string]any { return map[string]any{"idpEntityId": id, "idpCertificate": cert} }

	for name, c := range map[string]struct {
		from, to map[string]any
		want     bool
	}{
		"the same URL":            {url("https://a.example/m"), url("https://a.example/m"), false},
		"another URL":             {url("https://a.example/m"), url("https://b.example/m"), true},
		"from a URL to an entity": {url("https://a.example/m"), entity("b", "1"), true},
		"a new certificate":       {entity("a", "1"), entity("a", "2"), false},
		"another entity":          {entity("a", "1"), entity("b", "1"), true},
	} {
		a, b := &Connection{Type: core.SSOTypeSAML, Config: c.from}, &Connection{Type: core.SSOTypeSAML, Config: c.to}
		if got := ProviderReplaced(a, b); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
