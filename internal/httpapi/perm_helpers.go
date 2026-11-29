package httpapi

import (
	"context"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/permissions"
)

func (s *Server) checker() *permissions.Checker {
	return &permissions.Checker{Store: s.Store, Cloud: s.Cfg.CloudMode}
}

func (s *Server) canViewSharedWebsite(ctx context.Context, a *auth.Auth, websiteID string) (bool, error) {
	return s.checker().CanViewSharedWebsite(ctx, a, websiteID)
}

func (s *Server) canUpdateWebsite(ctx context.Context, a *auth.Auth, websiteID string) (bool, error) {
	return s.checker().CanUpdateWebsite(ctx, a, websiteID)
}

func (s *Server) canDeleteWebsite(ctx context.Context, a *auth.Auth, websiteID string) (bool, error) {
	return s.checker().CanDeleteWebsite(ctx, a, websiteID)
}

func (s *Server) canCreateWebsite(ctx context.Context, a *auth.Auth, teamID string, hasTeam bool) (bool, error) {
	c := s.checker()
	if hasTeam && teamID != "" {
		return c.CanCreateTeamWebsite(ctx, a, teamID)
	}
	return c.CanCreateWebsite(a), nil
}

func (s *Server) isEntityIDInUse(ctx context.Context, id string) (bool, error) {
	website, err := s.Store.GetWebsite(ctx, id)
	if err != nil {
		return false, err
	}
	if website != nil {
		return true, nil
	}
	u, err := s.Store.GetUserAny(ctx, id)
	if err != nil {
		return false, err
	}
	return u != nil, nil
}
