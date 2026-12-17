// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package live

import "testing"

func TestReleaseGrant(t *testing.T) {
	const expiry = "2026-12-15"
	grant := releaseGrant{Token: "fixture", Level: 40, Scopes: []string{"api"}, Expires: expiry}
	if !grant.valid(expiry, 40) || grant.valid("2026-12-16", 40) || grant.valid(expiry, 20) {
		t.Fatal("expected the requested expiry only")
	}
	grant.Level = 50
	if grant.valid(expiry, 40) {
		t.Fatal("accepted owner access")
	}
	grant.Level = 30
	if !grant.valid(expiry, 30) || grant.valid(expiry, 40) || grant.valid(expiry, 20) {
		t.Fatal("publication must use exactly Developer access")
	}
	grant.Level = 20
	if !grant.valid(expiry, 20) || grant.valid(expiry, 40) {
		t.Fatal("reporting and release roles are not interchangeable")
	}
	grant.Scopes = append(grant.Scopes, "write_repository")
	if grant.valid(expiry, 20) {
		t.Fatal("accepted additional scope")
	}
}

func TestPinnedPublication(t *testing.T) {
	consumer := Repo{ID: 1, PublicationID: 2, PublicationProject: "lab/images"}
	target := Repo{ID: 2, Owner: "lab", Name: "images"}
	if !pinnedPublication(consumer, target) {
		t.Fatal("rejected pinned target")
	}
	for _, wrong := range []Repo{{ID: 3, Owner: "lab", Name: "images"}, {ID: 2, Owner: "other", Name: "images"}} {
		if pinnedPublication(consumer, wrong) {
			t.Fatal("accepted different publication identity")
		}
	}
	consumer.ID = target.ID
	if pinnedPublication(consumer, target) {
		t.Fatal("accepted publication in the consumer project")
	}
}

func TestRegistryGrant(t *testing.T) {
	const expiry = "2026-12-15"
	grant := registryGrant{Username: "test", Token: "fixture", Scopes: []string{"write_registry", "read_registry"}, ExpiresAt: expiry + "T00:00:00.000Z"}
	if !grant.valid(expiry, true) || grant.valid("2026-12-16", true) || grant.valid(expiry, false) {
		t.Fatal("expected the requested expiry only")
	}
	grant.Scopes = []string{"read_registry"}
	if !grant.valid(expiry, false) || grant.valid(expiry, true) {
		t.Fatal("parent reader and publisher are not interchangeable")
	}
	for _, scopes := range [][]string{{"write_registry"}, {"read_registry", "read_registry"}, {"read_registry", "write_registry", "read_repository"}} {
		grant.Scopes = scopes
		if grant.valid(expiry, true) || grant.valid(expiry, false) {
			t.Errorf("accepted scopes %v", scopes)
		}
	}
}
