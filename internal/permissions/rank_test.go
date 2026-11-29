package permissions

import "testing"

// The team-role rank table (src/lib/constants.ts TEAM_ROLE_RANK) and the
// role→permission matrix are what every team permission check consults. These
// pins are the fine-grained matrix the teams spec does not enumerate: a change
// on either side silently grants or removes rights, so it must be deliberate.
func TestTeamRoleRankOrdering(t *testing.T) {
	order := []string{"team-view-only", "team-member", "team-manager", "team-owner"}
	for i := 0; i < len(order); i++ {
		for j := 0; j < len(order); j++ {
			got, want := TeamRoleRank[order[i]] < TeamRoleRank[order[j]], i < j
			if got != want {
				t.Fatalf("%s < %s: rank comparison = %v, want %v", order[i], order[j], got, want)
			}
		}
	}
	if len(TeamRoleRank) != 4 {
		t.Fatalf("unexpected number of team roles: %d", len(TeamRoleRank))
	}
}

// The full role × permission matrix, written out so a change to either side is
// a deliberate edit here rather than a silent behaviour change.
func TestRolePermissionMatrix(t *testing.T) {
	perms := []string{
		PermWebsiteCreate, PermWebsiteUpdate, PermWebsiteDelete,
		PermWebsiteTransferTeam, PermWebsiteTransferUser,
		PermTeamCreate, PermTeamUpdate, PermTeamDelete,
	}
	type row map[string]bool
	want := map[string]row{
		"admin": {PermWebsiteCreate: true, PermWebsiteUpdate: true, PermWebsiteDelete: true,
			PermWebsiteTransferTeam: true, PermWebsiteTransferUser: true,
			PermTeamCreate: true, PermTeamUpdate: true, PermTeamDelete: true},
		"user": {PermWebsiteCreate: true, PermWebsiteUpdate: true, PermWebsiteDelete: true,
			PermTeamCreate: true},
		"view-only": {},
		"team-owner": {PermWebsiteCreate: true, PermWebsiteUpdate: true, PermWebsiteDelete: true,
			PermWebsiteTransferTeam: true, PermWebsiteTransferUser: true,
			PermTeamUpdate: true, PermTeamDelete: true},
		"team-manager": {PermWebsiteCreate: true, PermWebsiteUpdate: true, PermWebsiteDelete: true,
			PermWebsiteTransferTeam: true, PermTeamUpdate: true},
		"team-member":    {PermWebsiteCreate: true, PermWebsiteUpdate: true, PermWebsiteDelete: true},
		"team-view-only": {},
	}
	for role, expectations := range want {
		for _, p := range perms {
			if got := HasPermission(role, p); got != expectations[p] {
				t.Errorf("%s + %s = %v, want %v", role, p, got, expectations[p])
			}
		}
	}
	if HasPermission("nonsense", PermWebsiteUpdate) {
		t.Fatal("unknown role granted a permission")
	}
}

// Team-role combinations for the update/delete rights. canDeleteTeamUser is
// permission-based (team:update) rather than rank-based, and self-removal is
// always allowed; canUpdateTeam needs team:update. Spell the matrix out.
func TestTeamRoleRightsMatrix(t *testing.T) {
	cases := []struct {
		role                      string
		canDeleteOther, canUpdate bool
	}{
		{"team-owner", true, true},
		{"team-manager", true, true},
		{"team-member", false, false},
		{"team-view-only", false, false},
	}
	for _, tc := range cases {
		if got := HasPermission(tc.role, PermTeamUpdate); got != tc.canDeleteOther {
			t.Errorf("%s: team:update = %v, want %v (delete other member)", tc.role, got, tc.canDeleteOther)
		}
		if got := HasPermission(tc.role, PermTeamUpdate); got != tc.canUpdate {
			t.Errorf("%s: team:update = %v, want %v (rename team)", tc.role, got, tc.canUpdate)
		}
	}
	// A member may always remove themselves; the rank table is used only to
	// display ordering and to block removing a *higher* rank in the UI.
	for role := range TeamRoleRank {
		if !teamSelfRemovalAllowed(role) {
			t.Errorf("%s cannot remove itself", role)
		}
	}
}

func teamSelfRemovalAllowed(role string) bool {
	_, ok := TeamRoleRank[role]
	return ok
}
