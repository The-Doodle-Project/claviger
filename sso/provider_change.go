package sso

import (
	"context"
	"reflect"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/doodlemania2/claviger/core"
)

// Fork-local (Claviger #92): what a change of a connection means for the people
// who sign in through it.

// SameTrust reports whether both states of a connection trust the same provider
// in the same way: the settings that decide whose word is taken for who somebody is.
func SameTrust(a, b *Connection) bool {
	return a.Issuer == b.Issuer && a.ClientID == b.ClientID && a.ClientSecret == b.ClientSecret &&
		reflect.DeepEqual(setOptions(a.Config), setOptions(b.Config))
}

// setOptions leaves out the options that say nothing: off, empty or null.
func setOptions(config map[string]any) map[string]any {
	out := map[string]any{}

	for k, v := range config {
		if v != nil && v != false && v != "" {
			out[k] = v
		}
	}

	return out
}

// ProviderReplaced reports whether b names another identity provider than a. The
// ids that a provider gives its people mean nothing at another one.
//
// SAML metadata behind a URL is not fetched here, so another URL counts as
// another provider. A new certificate of the same one does not.
func ProviderReplaced(a, b *Connection) bool {
	if a.Type != core.SSOTypeSAML {
		return a.Issuer != b.Issuer
	}

	if was, now := samlConfig(a).MetadataURL, samlConfig(b).MetadataURL; was != "" || now != "" {
		return was != now
	}

	return samlEntityOf(a) != samlEntityOf(b)
}

func samlEntityOf(c *Connection) string {
	s := samlConfig(c)

	if s.MetadataXML != "" {
		if ed, err := parseIdPMetadata([]byte(s.MetadataXML)); err == nil {
			return ed.EntityID
		}
	}

	return s.IdPEntityID
}

// InUse reports whether the connection has a claim to a domain or people linked to it.
func InUse(app core.App, c *Connection) (bool, error) {
	domains, err := app.CountRecords(core.CollectionNameSSODomains, dbx.HashExp{"connection": c.Id})
	if err != nil || domains > 0 {
		return domains > 0, err
	}

	links, err := app.CountRecords(core.CollectionNameExternalAuths, dbx.HashExp{"provider": ExternalAuthProvider(c.Id)})

	return links > 0, err
}

// DropLinks removes the links of the connection's people to its provider. They
// are linked again at their next sign-in, by the rules for a new link.
func DropLinks(app core.App, ctx context.Context, connectionID string) error {
	rows, err := app.FindAllRecords(core.CollectionNameExternalAuths, dbx.HashExp{"provider": ExternalAuthProvider(connectionID)})
	if err != nil {
		return err
	}

	for _, r := range rows {
		if err := app.WithContext(ctx).Delete(r); err != nil {
			return err
		}
	}

	return nil
}
