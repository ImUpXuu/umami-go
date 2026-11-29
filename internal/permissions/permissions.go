// Package permissions ports src/permissions/*.ts. Everything here is async in the
// reference because it hits the database; the Go versions take a context.
//
// Rules that matter for parity:
//   - admins short-circuit to true for every view/update/delete check;
//   - personal resources check ownership only (the global role is NOT consulted
//     for update/delete — a view-only user who owns a website can still edit it);
//   - team resources require membership plus the team-role permission;
//   - billing is a no-op outside CLOUD_MODE, so isPastDue is always false here;
//   - share tokens grant specific sections, never write access.
package permissions

import (
	"context"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/queries"
)

// Role permission strings, src/lib/constants.ts:197-207.
const (
	PermAll                 = "all"
	PermWebsiteCreate       = "website:create"
	PermWebsiteUpdate       = "website:update"
	PermWebsiteDelete       = "website:delete"
	PermWebsiteTransferTeam = "website:transfer-to-team"
	PermWebsiteTransferUser = "website:transfer-to-user"
	PermTeamCreate          = "team:create"
	PermTeamUpdate          = "team:update"
	PermTeamDelete          = "team:delete"
)

var rolePermissions = map[string][]string{
	"admin":     {PermAll},
	"user":      {PermWebsiteCreate, PermWebsiteUpdate, PermWebsiteDelete, PermTeamCreate},
	"view-only": {},
	"team-owner": {
		PermTeamUpdate, PermTeamDelete, PermWebsiteCreate, PermWebsiteUpdate, PermWebsiteDelete,
		PermWebsiteTransferTeam, PermWebsiteTransferUser,
	},
	"team-manager": {
		PermTeamUpdate, PermWebsiteCreate, PermWebsiteUpdate, PermWebsiteDelete, PermWebsiteTransferTeam,
	},
	"team-member":    {PermWebsiteCreate, PermWebsiteUpdate, PermWebsiteDelete},
	"team-view-only": {},
}

// TeamRoleRank mirrors TEAM_ROLE_RANK (constants.ts:190-195).
var TeamRoleRank = map[string]int{
	"team-view-only": 0,
	"team-member":    1,
	"team-manager":   2,
	"team-owner":     3,
}

func HasPermission(role, perm string) bool {
	for _, p := range rolePermissions[role] {
		if p == PermAll || p == perm {
			return true
		}
	}
	return false
}

// IsAdmin mirrors `auth.user.isAdmin` (role === 'admin').
func IsAdmin(a *auth.Auth) bool { return a != nil && a.User != nil && a.User.Role == "admin" }

type Checker struct {
	Store *queries.Store
	Cloud bool
}

// ShareIncludesWebsite mirrors shareTokenIncludesWebsite().
func ShareIncludesWebsite(a *auth.Auth, websiteID string) bool {
	if a == nil || a.ShareToken == nil {
		return false
	}
	st := a.ShareToken
	if st.WebsiteID == websiteID || st.PixelID == websiteID || st.LinkID == websiteID {
		return true
	}
	for _, id := range st.WebsiteIDs {
		if id == websiteID {
			return true
		}
	}
	for _, id := range st.PixelIDs {
		if id == websiteID {
			return true
		}
	}
	for _, id := range st.LinkIDs {
		if id == websiteID {
			return true
		}
	}
	return false
}

// CanViewWebsite mirrors canViewWebsite(): admin, share token, owner, or team member.
func (c *Checker) CanViewWebsite(ctx context.Context, a *auth.Auth, websiteID string) (bool, error) {
	if IsAdmin(a) {
		return true, nil
	}
	if ShareIncludesWebsite(a, websiteID) {
		return true, nil
	}
	if a == nil || a.User == nil {
		return false, nil
	}
	website, err := c.Store.GetWebsite(ctx, websiteID)
	if err != nil || website == nil {
		return false, err
	}
	if website.UserID != nil {
		return a.User.ID == *website.UserID, nil
	}
	if website.TeamID != nil {
		tu, err := c.Store.GetTeamUser(ctx, *website.TeamID, a.User.ID)
		return tu != nil, err
	}
	return false, nil
}

// CanViewBatchWebsites mirrors canViewBatchWebsites(): ids the caller cannot see
// are silently dropped.
func (c *Checker) CanViewBatchWebsites(ctx context.Context, a *auth.Auth, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return []string{}, nil
	}
	seen := map[string]bool{}
	unique := make([]string, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if IsAdmin(a) {
		return unique, nil
	}
	if a == nil {
		return []string{}, nil
	}
	if a.User == nil {
		var out []string
		for _, id := range unique {
			if ShareIncludesWebsite(a, id) {
				out = append(out, id)
			}
		}
		return out, nil
	}
	var out []string
	for _, id := range unique {
		if ShareIncludesWebsite(a, id) {
			out = append(out, id)
			continue
		}
		website, err := c.Store.GetWebsite(ctx, id)
		if err != nil {
			return nil, err
		}
		if website == nil {
			continue
		}
		if website.UserID != nil && *website.UserID == a.User.ID {
			out = append(out, id)
			continue
		}
		if website.TeamID != nil {
			tu, err := c.Store.GetTeamUser(ctx, *website.TeamID, a.User.ID)
			if err != nil {
				return nil, err
			}
			if tu != nil {
				out = append(out, id)
			}
		}
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// canViewWebsiteSection is the share-aware read check and the section gate used by
// analytics endpoints: a signed-in user's own access never falls back to the token.
func (c *Checker) canUserViewWebsite(ctx context.Context, a *auth.Auth, websiteID string) (bool, error) {
	if a == nil || a.User == nil {
		return false, nil
	}
	userOnly := &auth.Auth{User: a.User}
	return c.CanViewWebsite(ctx, userOnly, websiteID)
}

// CanViewWebsiteSection mirrors canViewWebsiteSection().
func (c *Checker) CanViewWebsiteSection(ctx context.Context, a *auth.Auth, websiteID string, sections ...string) (bool, error) {
	if ok, err := c.canUserViewWebsite(ctx, a, websiteID); ok || err != nil {
		return ok, err
	}
	if a == nil || a.ShareToken == nil || !ShareIncludesWebsite(a, websiteID) {
		return false, nil
	}
	params := a.ShareToken.Parameters
	hasSectionParameters := false
	for k, v := range params {
		if k == "allowFilter" {
			continue
		}
		if _, isBool := v.(bool); isBool {
			hasSectionParameters = true
			break
		}
	}
	if !hasSectionParameters {
		if a.ShareToken.ShareType == 4 { // board share
			for _, s := range sections {
				if s != "sessions" {
					return true, nil
				}
			}
			return false, nil
		}
		return true, nil
	}
	for _, s := range sections {
		if v, ok := params[s].(bool); ok && v {
			return true, nil
		}
	}
	return false, nil
}

// CanViewSharedWebsite mirrors canViewSharedWebsite().
func (c *Checker) CanViewSharedWebsite(ctx context.Context, a *auth.Auth, websiteID string) (bool, error) {
	if ok, err := c.canUserViewWebsite(ctx, a, websiteID); ok || err != nil {
		return ok, err
	}
	return ShareIncludesWebsite(a, websiteID), nil
}

// CanViewAuthenticatedWebsite mirrors canViewAuthenticatedWebsite(): share tokens
// are never accepted (export, heatmaps, replay lists).
func (c *Checker) CanViewAuthenticatedWebsite(ctx context.Context, a *auth.Auth, websiteID string) (bool, error) {
	return c.canUserViewWebsite(ctx, a, websiteID)
}

// CanCreateWebsite mirrors canCreateWebsite(): billing ok (always self-hosted) and
// the global website:create permission.
func (c *Checker) CanCreateWebsite(a *auth.Auth) bool {
	if a == nil || a.User == nil {
		return false
	}
	if a.User.Role == "admin" {
		return true
	}
	return HasPermission(a.User.Role, PermWebsiteCreate)
}

// CanCreateTeamWebsite mirrors canCreateTeamWebsite(): the global role must allow
// creation AND the caller must be a team member whose team role allows it.
func (c *Checker) CanCreateTeamWebsite(ctx context.Context, a *auth.Auth, teamID string) (bool, error) {
	if a == nil || a.User == nil {
		return false, nil
	}
	if a.User.Role == "admin" {
		return true, nil
	}
	if !HasPermission(a.User.Role, PermWebsiteCreate) {
		return false, nil
	}
	tu, err := c.Store.GetTeamUser(ctx, teamID, a.User.ID)
	if err != nil || tu == nil {
		return false, err
	}
	return HasPermission(tu.Role, PermWebsiteCreate), nil
}

func (c *Checker) hasWebsiteAccess(ctx context.Context, a *auth.Auth, websiteID, teamPerm string, personalOwnerOnly bool) (bool, error) {
	if a == nil || a.User == nil {
		return false, nil
	}
	if a.User.Role == "admin" {
		return true, nil
	}
	website, err := c.Store.GetWebsite(ctx, websiteID)
	if err != nil || website == nil {
		return false, err
	}
	if website.UserID != nil {
		return a.User.ID == *website.UserID, nil
	}
	if website.TeamID != nil {
		tu, err := c.Store.GetTeamUser(ctx, *website.TeamID, a.User.ID)
		if err != nil || tu == nil {
			return false, err
		}
		return HasPermission(tu.Role, teamPerm), nil
	}
	return false, nil
}

func (c *Checker) CanUpdateWebsite(ctx context.Context, a *auth.Auth, websiteID string) (bool, error) {
	return c.hasWebsiteAccess(ctx, a, websiteID, PermWebsiteUpdate, true)
}

func (c *Checker) CanDeleteWebsite(ctx context.Context, a *auth.Auth, websiteID string) (bool, error) {
	return c.hasWebsiteAccess(ctx, a, websiteID, PermWebsiteDelete, true)
}

// CanTransferWebsiteToUser mirrors canTransferWebsiteToUser(): a team website can
// be pulled to *yourself* by a role holding website:transfer-to-user.
func (c *Checker) CanTransferWebsiteToUser(ctx context.Context, a *auth.Auth, websiteID, targetUserID string) (bool, error) {
	if a == nil || a.User == nil {
		return false, nil
	}
	if a.User.Role == "admin" {
		return true, nil
	}
	website, err := c.Store.GetWebsite(ctx, websiteID)
	if err != nil || website == nil {
		return false, err
	}
	if website.TeamID != nil && a.User.ID == targetUserID {
		tu, err := c.Store.GetTeamUser(ctx, *website.TeamID, targetUserID)
		if err != nil || tu == nil {
			return false, err
		}
		return HasPermission(tu.Role, PermWebsiteTransferUser), nil
	}
	return false, nil
}

// CanTransferWebsiteToTeam mirrors canTransferWebsiteToTeam(): only the personal
// owner can hand a website to a team they belong to.
func (c *Checker) CanTransferWebsiteToTeam(ctx context.Context, a *auth.Auth, websiteID, teamID string) (bool, error) {
	if a == nil || a.User == nil {
		return false, nil
	}
	if a.User.Role == "admin" {
		return true, nil
	}
	website, err := c.Store.GetWebsite(ctx, websiteID)
	if err != nil || website == nil {
		return false, err
	}
	if website.UserID != nil && *website.UserID == a.User.ID {
		tu, err := c.Store.GetTeamUser(ctx, teamID, a.User.ID)
		if err != nil || tu == nil {
			return false, err
		}
		return HasPermission(tu.Role, PermWebsiteTransferTeam), nil
	}
	return false, nil
}

// CanViewTeam mirrors canViewTeam(): membership (plus billing, a no-op here).
func (c *Checker) CanViewTeam(ctx context.Context, a *auth.Auth, teamID string) (bool, error) {
	if a == nil || a.User == nil {
		return false, nil
	}
	if a.User.Role == "admin" {
		return true, nil
	}
	tu, err := c.Store.GetTeamUser(ctx, teamID, a.User.ID)
	return tu != nil, err
}

func (c *Checker) CanCreateTeam(a *auth.Auth) bool {
	if a == nil || a.User == nil {
		return false
	}
	if a.User.Role == "admin" {
		return true
	}
	return HasPermission(a.User.Role, PermTeamCreate)
}

func (c *Checker) CanUpdateTeam(ctx context.Context, a *auth.Auth, teamID string) (bool, error) {
	if a == nil || a.User == nil {
		return false, nil
	}
	if a.User.Role == "admin" {
		return true, nil
	}
	tu, err := c.Store.GetTeamUser(ctx, teamID, a.User.ID)
	if err != nil || tu == nil {
		return false, err
	}
	return HasPermission(tu.Role, PermTeamUpdate), nil
}

func (c *Checker) CanDeleteTeam(ctx context.Context, a *auth.Auth, teamID string) (bool, error) {
	if a == nil || a.User == nil {
		return false, nil
	}
	if a.User.Role == "admin" {
		return true, nil
	}
	tu, err := c.Store.GetTeamUser(ctx, teamID, a.User.ID)
	if err != nil || tu == nil {
		return false, err
	}
	return HasPermission(tu.Role, PermTeamDelete), nil
}

// CanDeleteTeamUser mirrors canDeleteTeamUser(): self-removal is always allowed for
// members; removing others needs team:update.
func (c *Checker) CanDeleteTeamUser(ctx context.Context, a *auth.Auth, teamID, removeUserID string) (bool, error) {
	if a == nil || a.User == nil {
		return false, nil
	}
	if a.User.Role == "admin" {
		return true, nil
	}
	if removeUserID == a.User.ID {
		return true, nil
	}
	tu, err := c.Store.GetTeamUser(ctx, teamID, a.User.ID)
	if err != nil || tu == nil {
		return false, err
	}
	return HasPermission(tu.Role, PermTeamUpdate), nil
}

// User permission helpers (src/permissions/user.ts).
func CanCreateUser(a *auth.Auth) bool { return IsAdmin(a) }

func CanViewUser(a *auth.Auth, viewedUserID string) bool {
	if a == nil || a.User == nil {
		return false
	}
	if a.User.Role == "admin" {
		return true
	}
	return a.User.ID == viewedUserID
}

func CanUpdateUser(a *auth.Auth, viewedUserID string) bool { return CanViewUser(a, viewedUserID) }

func CanDeleteUser(a *auth.Auth) bool { return IsAdmin(a) }

func CanViewUsers(a *auth.Auth) bool { return IsAdmin(a) }

// entityOwner resolves an id across the entity tables the way src/lib/entity.ts
// getEntity() does (website → link → pixel → board), returning owner ids.
func (c *Checker) entityOwner(ctx context.Context, entityID string) (userID, teamID *string, found bool, err error) {
	if w, err := c.Store.GetWebsite(ctx, entityID); err != nil {
		return nil, nil, false, err
	} else if w != nil {
		return w.UserID, w.TeamID, true, nil
	}
	if l, err := c.Store.GetLink(ctx, entityID); err != nil {
		return nil, nil, false, err
	} else if l != nil {
		return l.UserID, l.TeamID, true, nil
	}
	if p, err := c.Store.GetPixel(ctx, entityID); err != nil {
		return nil, nil, false, err
	} else if p != nil {
		return p.UserID, p.TeamID, true, nil
	}
	if b, err := c.Store.GetBoard(ctx, entityID); err != nil {
		return nil, nil, false, err
	} else if b != nil {
		return b.UserID, b.TeamID, true, nil
	}
	return nil, nil, false, nil
}

// CanViewEntity mirrors canViewEntity(): admin, share-token id match, owner, or
// team member.
func (c *Checker) CanViewEntity(ctx context.Context, a *auth.Auth, entityID string) (bool, error) {
	if IsAdmin(a) {
		return true, nil
	}
	if ShareIncludesWebsite(a, entityID) {
		return true, nil
	}
	if a == nil || a.User == nil {
		return false, nil
	}
	userID, teamID, found, err := c.entityOwner(ctx, entityID)
	if err != nil || !found {
		return false, err
	}
	if userID != nil {
		return a.User.ID == *userID, nil
	}
	if teamID != nil {
		tu, err := c.Store.GetTeamUser(ctx, *teamID, a.User.ID)
		return tu != nil, err
	}
	return false, nil
}

// CanUpdateEntity mirrors canUpdateEntity().
func (c *Checker) CanUpdateEntity(ctx context.Context, a *auth.Auth, entityID string) (bool, error) {
	return c.entityWrite(ctx, a, entityID, PermWebsiteUpdate)
}

// CanDeleteEntity mirrors canDeleteEntity().
func (c *Checker) CanDeleteEntity(ctx context.Context, a *auth.Auth, entityID string) (bool, error) {
	return c.entityWrite(ctx, a, entityID, PermWebsiteDelete)
}

func (c *Checker) entityWrite(ctx context.Context, a *auth.Auth, entityID, teamPerm string) (bool, error) {
	if a == nil || a.User == nil {
		return false, nil
	}
	if a.User.Role == "admin" {
		return true, nil
	}
	userID, teamID, found, err := c.entityOwner(ctx, entityID)
	if err != nil || !found {
		return false, err
	}
	if userID != nil {
		return a.User.ID == *userID, nil
	}
	if teamID != nil {
		tu, err := c.Store.GetTeamUser(ctx, *teamID, a.User.ID)
		if err != nil || tu == nil {
			return false, err
		}
		return HasPermission(tu.Role, teamPerm), nil
	}
	return false, nil
}

// CanViewLink / CanUpdateLink / CanDeleteLink / CanViewPixel / … are the same
// rules applied to their own tables (src/permissions/link.ts, pixel.ts).
func (c *Checker) CanViewLink(ctx context.Context, a *auth.Auth, id string) (bool, error) {
	return c.CanViewEntity(ctx, a, id)
}

func (c *Checker) CanUpdateLink(ctx context.Context, a *auth.Auth, id string) (bool, error) {
	return c.CanUpdateEntity(ctx, a, id)
}

func (c *Checker) CanDeleteLink(ctx context.Context, a *auth.Auth, id string) (bool, error) {
	return c.CanDeleteEntity(ctx, a, id)
}

func (c *Checker) CanViewPixel(ctx context.Context, a *auth.Auth, id string) (bool, error) {
	return c.CanViewEntity(ctx, a, id)
}

func (c *Checker) CanUpdatePixel(ctx context.Context, a *auth.Auth, id string) (bool, error) {
	return c.CanUpdateEntity(ctx, a, id)
}

func (c *Checker) CanDeletePixel(ctx context.Context, a *auth.Auth, id string) (bool, error) {
	return c.CanDeleteEntity(ctx, a, id)
}

// CanViewWebsiteSectionRows mirrors canViewWebsiteSectionRows(): board shares
// only render aggregates, so they cannot read per-visitor rows.
func (c *Checker) CanViewWebsiteSectionRows(ctx context.Context, a *auth.Auth, websiteID string, sections ...string) (bool, error) {
	if ok, err := c.canUserViewWebsite(ctx, a, websiteID); ok || err != nil {
		return ok, err
	}
	if a == nil || a.ShareToken == nil {
		return false, nil
	}
	if a.ShareToken.ShareType == 4 { // board share
		return false, nil
	}
	return c.CanViewWebsiteSection(ctx, a, websiteID, sections...)
}

// CanViewSharedWebsiteFilters mirrors canViewSharedWebsiteFilters(): the share
// token must include the website and allow filtering.
func (c *Checker) CanViewSharedWebsiteFilters(ctx context.Context, a *auth.Auth, websiteID string) (bool, error) {
	if ok, err := c.canUserViewWebsite(ctx, a, websiteID); ok || err != nil {
		return ok, err
	}
	if a == nil || a.ShareToken == nil || !ShareIncludesWebsite(a, websiteID) {
		return false, nil
	}
	if allow, present := a.ShareToken.Parameters["allowFilter"].(bool); present && !allow {
		return false, nil
	}
	return true, nil
}

// reportSection mirrors getReportSection() in src/permissions/report.ts.
func reportSection(reportType string) string {
	switch reportType {
	case "attribution", "breakdown", "performance", "retention", "revenue", "utm":
		return reportType
	case "funnel":
		return "funnels"
	case "goal":
		return "goals"
	case "journey":
		return "journeys"
	}
	return ""
}

// CanViewReport mirrors canViewReport(): admins always; the owner (billing is
// never past due outside cloud mode); otherwise the report's section.
func (c *Checker) CanViewReport(ctx context.Context, a *auth.Auth, reportType, reportWebsiteID, reportUserID string) (bool, error) {
	if a == nil {
		return false, nil
	}
	if IsAdmin(a) {
		return true, nil
	}
	if a.User != nil && a.User.ID == reportUserID {
		return true, nil
	}
	if section := reportSection(reportType); section != "" {
		return c.CanViewWebsiteSection(ctx, a, reportWebsiteID, section)
	}
	if a.User == nil {
		return false, nil
	}
	return c.CanViewWebsite(ctx, a, reportWebsiteID)
}

// CanUpdateReport mirrors canUpdateReport().
func (c *Checker) CanUpdateReport(ctx context.Context, a *auth.Auth, reportWebsiteID, reportUserID string) (bool, error) {
	if a == nil || a.User == nil {
		return false, nil
	}
	if IsAdmin(a) {
		return true, nil
	}
	if a.User.ID == reportUserID {
		return true, nil
	}
	return c.CanUpdateWebsite(ctx, a, reportWebsiteID)
}

// CanDeleteReport mirrors canDeleteReport().
func (c *Checker) CanDeleteReport(ctx context.Context, a *auth.Auth, reportWebsiteID, reportUserID string) (bool, error) {
	if a == nil || a.User == nil {
		return false, nil
	}
	if IsAdmin(a) {
		return true, nil
	}
	if a.User.ID == reportUserID {
		return true, nil
	}
	return c.CanDeleteWebsite(ctx, a, reportWebsiteID)
}
