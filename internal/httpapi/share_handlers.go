package httpapi

import (
	"context"
	"encoding/json"
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/models"
	"github.com/umami-go/umami/internal/queries"
)

// handleCreateShare ports POST /api/share.
func (s *Server) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	entityID := rc.Body.String("entityId")
	if entityID != "" && !isUUID(entityID) {
		rc.Body.Err().Add("entityId", "Invalid UUID")
	}
	// reportResultSchema's shareType is z.coerce.number().int(); a missing value
	// reports NaN, and `parameters` is z.record() ("expected record").
	shareType, okType := rc.Body.Int("shareType")
	if !okType && !rc.Body.Present("shareType") {
		rc.Body.Err().Add("shareType", "Invalid input: expected number, received NaN")
	}
	name, okName := rc.Body.TrimmedString("name", 0, 200)
	slug, hasSlug := rc.Body.OptionalString("slug")
	if hasSlug && len(slug) > 100 {
		rc.Body.Err().Add("slug", "Too big: expected string to have <=100 characters")
	}
	params, okParams := rc.Body.Object("parameters")
	if !rc.Body.Present("parameters") {
		rc.Body.Err().Add("parameters", "Invalid input: expected record, received undefined")
	}
	if verr := rc.Body.ErrOrNil(); verr != nil || !okType || !okName || !okParams {
		if verr == nil {
			verr = rc.Body.Err()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	allowed, err := s.checker().CanUpdateEntity(r.Context(), rc.Auth, entityID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	if !hasSlug || slug == "" {
		slug = randomString(16)
	}
	raw, _ := json.Marshal(params)
	share, err := s.Store.CreateShare(r.Context(), models.Share{
		ID: newUUID(), EntityID: entityID, ShareType: int(shareType), Name: name, Slug: slug,
		Parameters: raw,
	})
	if err != nil {
		if err == queries.ErrNotUnique {
			httpx.BadRequest(w, httpx.ErrorBody{"message": "That slug is already taken."})
			return
		}
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, share)
}

// handleShareBySlug ports GET /api/share/{slug} (unauthenticated).
func (s *Server) handleShareBySlug(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	share, err := s.Store.GetShareByCode(r.Context(), slug)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if share == nil {
		httpx.NotFound(w, nil)
		return
	}
	data := map[string]any{
		"shareId":    share.ID,
		"shareType":  share.ShareType,
		"parameters": rawOrEmptyObject(share.Parameters),
	}
	// The reference resolves the entity per share type and deletes nothing; an
	// unresolvable entity is a 404. Link and pixel shares expose the entity id
	// under both `websiteId` and their own key.
	switch share.ShareType {
	case 1: // website
		entity, err := s.Store.GetWebsite(r.Context(), share.EntityID)
		if err != nil || entity == nil {
			httpx.NotFound(w, nil)
			return
		}
		data["websiteId"] = share.EntityID
	case 2: // link
		entity, err := s.Store.GetLink(r.Context(), share.EntityID)
		if err != nil || entity == nil {
			httpx.NotFound(w, nil)
			return
		}
		data["websiteId"] = share.EntityID
		data["linkId"] = share.EntityID
	case 3: // pixel
		entity, err := s.Store.GetPixel(r.Context(), share.EntityID)
		if err != nil || entity == nil {
			httpx.NotFound(w, nil)
			return
		}
		data["websiteId"] = share.EntityID
		data["pixelId"] = share.EntityID
	case 4: // board
		board, err := s.Store.GetBoard(r.Context(), share.EntityID)
		if err != nil || board == nil {
			httpx.NotFound(w, nil)
			return
		}
		data["boardId"] = share.EntityID
		websiteIDs, pixelIDs, linkIDs := s.boardEntityIDs(r, board)
		data["websiteIds"] = websiteIDs
		data["pixelIds"] = pixelIDs
		data["linkIds"] = linkIDs
	default:
		httpx.NotFound(w, nil)
		return
	}
	token, err := s.Auth.Secret.SignJWT(shareClaims(data))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	data["token"] = token
	httpx.WriteJSON(w, 200, data)
}

func shareClaims(data map[string]any) map[string]any {
	claims := map[string]any{"type": auth.TokenTypeShare}
	for k, v := range data {
		claims[k] = v
	}
	return claims
}

func rawOrEmptyObject(raw json.RawMessage) any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return map[string]any{}
	}
	return v
}

func (s *Server) handleGetShare(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	share, err := s.Store.GetShare(r.Context(), chi.URLParam(r, "shareId"))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if share == nil {
		httpx.NotFound(w, nil)
		return
	}
	allowed, err := s.canViewEntity(r.Context(), rc.Auth, share.EntityID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	httpx.WriteJSON(w, 200, share)
}

func (s *Server) handleUpdateShare(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	name, okName := rc.Body.TrimmedString("name", 0, 200)
	slug, okSlug := rc.Body.TrimmedString("slug", 0, 100)
	params, okParams := rc.Body.Object("parameters")
	if !rc.Body.Present("parameters") {
		rc.Body.Err().Add("parameters", "Invalid input: expected record, received undefined")
	}
	if verr := rc.Body.ErrOrNil(); verr != nil || !okName || !okSlug || !okParams {
		if verr == nil {
			verr = rc.Body.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	share, err := s.Store.GetShare(r.Context(), chi.URLParam(r, "shareId"))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if share == nil {
		httpx.NotFound(w, nil)
		return
	}
	allowed, err := s.canUpdateEntity(r.Context(), rc.Auth, share.EntityID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	raw, _ := json.Marshal(params)
	updated, err := s.Store.UpdateShare(r.Context(), share.ID, name, slug, raw)
	if err != nil {
		if err == queries.ErrNotUnique {
			httpx.BadRequest(w, httpx.ErrorBody{"message": "That slug is already taken."})
			return
		}
		log.Printf("update share: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, updated)
}

func (s *Server) handleDeleteShare(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	share, err := s.Store.GetShare(r.Context(), chi.URLParam(r, "shareId"))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if share == nil {
		httpx.NotFound(w, nil)
		return
	}
	allowed, err := s.canDeleteEntity(r.Context(), rc.Auth, share.EntityID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	if err := s.Store.DeleteShare(r.Context(), share.ID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

// handleListWebsiteShares ports GET /api/websites/{id}/shares.
func (s *Server) handleListWebsiteShares(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	allowed, err := s.checker().CanViewAuthenticatedWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	opt := listOptionsFrom(rc.Query)
	if verr := rc.Query.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	page, err := s.Store.GetSharesByEntityID(r.Context(), websiteID, opt)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

// handleCreateWebsiteShare ports POST /api/websites/{id}/shares.
func (s *Server) handleCreateWebsiteShare(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	name, okName := rc.Body.TrimmedString("name", 0, 200)
	params, _ := rc.Body.Object("parameters")
	if verr := rc.Body.ErrOrNil(); verr != nil || !okName {
		if verr == nil {
			verr = rc.Body.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	allowed, err := s.canUpdateWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	if params == nil {
		params = map[string]any{}
	}
	raw, _ := json.Marshal(params)
	share, err := s.Store.CreateShare(r.Context(), models.Share{
		ID: newUUID(), EntityID: websiteID, ShareType: 1, Name: name,
		Slug: randomString(16), Parameters: raw,
	})
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, share)
}

func (s *Server) canViewEntity(ctx context.Context, a *auth.Auth, id string) (bool, error) {
	return s.checker().CanViewEntity(ctx, a, id)
}

func (s *Server) canUpdateEntity(ctx context.Context, a *auth.Auth, id string) (bool, error) {
	return s.checker().CanUpdateEntity(ctx, a, id)
}

func (s *Server) canDeleteEntity(ctx context.Context, a *auth.Auth, id string) (bool, error) {
	return s.checker().CanDeleteEntity(ctx, a, id)
}

// handleListLinkShares / handleCreateLinkShare port the link share sub-resource.
func (s *Server) handleListLinkShares(w http.ResponseWriter, r *http.Request) {
	s.entityShares(w, r, chi.URLParam(r, "linkId"), 2, false)
}

func (s *Server) handleCreateLinkShare(w http.ResponseWriter, r *http.Request) {
	s.createEntityShare(w, r, chi.URLParam(r, "linkId"), 2)
}

func (s *Server) handleListPixelShares(w http.ResponseWriter, r *http.Request) {
	s.entityShares(w, r, chi.URLParam(r, "pixelId"), 3, false)
}

func (s *Server) handleCreatePixelShare(w http.ResponseWriter, r *http.Request) {
	s.createEntityShare(w, r, chi.URLParam(r, "pixelId"), 3)
}

func (s *Server) entityShares(w http.ResponseWriter, r *http.Request, entityID string, shareType int, _ bool) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	allowed, err := s.checker().CanViewEntity(r.Context(), rc.Auth, entityID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	opt := listOptionsFrom(rc.Query)
	page, err := s.Store.GetSharesByEntityID(r.Context(), entityID, opt)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

func (s *Server) createEntityShare(w http.ResponseWriter, r *http.Request, entityID string, shareType int) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	name, okName := rc.Body.TrimmedString("name", 0, 200)
	params, _ := rc.Body.Object("parameters")
	if verr := rc.Body.ErrOrNil(); verr != nil || !okName {
		if verr == nil {
			verr = rc.Body.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	allowed, err := s.checker().CanUpdateEntity(r.Context(), rc.Auth, entityID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	if params == nil {
		params = map[string]any{}
	}
	raw, _ := json.Marshal(params)
	share, err := s.Store.CreateShare(r.Context(), models.Share{
		ID: newUUID(), EntityID: entityID, ShareType: shareType, Name: name,
		Slug: randomString(16), Parameters: raw,
	})
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, share)
}
