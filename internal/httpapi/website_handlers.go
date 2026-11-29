package httpapi

import (
	"log"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/models"
	"github.com/umami-go/umami/internal/queries"
)

// listOptionsFrom mirrors getQueryFilters() for the list endpoints: only the
// paging/sorting/search part is consumed here (pageSize defaults to 20).
func listOptionsFrom(p *httpx.Params) queries.ListOptions {
	opt := queries.ListOptions{Page: 1, PageSize: 20}
	if n, ok := p.Int("page"); ok {
		if n <= 0 {
			// z.coerce.number().int().positive()
			p.Err().Add("page", "Too small: expected number to be >0")
		} else {
			opt.Page = int(n)
		}
	}
	if n, ok := p.Int("pageSize"); ok {
		if n <= 0 {
			p.Err().Add("pageSize", "Too small: expected number to be >0")
		} else {
			opt.PageSize = int(n)
		}
	}
	if s, ok := p.OptionalString("orderBy"); ok {
		opt.OrderBy = s
	}
	if b, ok := p.OptionalSortBool("sortDescending"); ok {
		opt.SortDescending = b
	}
	if s, ok := p.OptionalString("search"); ok {
		opt.Search = s
	}
	return opt
}

// handleListWebsites ports GET /api/websites.
func (s *Server) handleListWebsites(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	p := rc.Query
	opt := listOptionsFrom(p)
	includeTeams := p.Has("includeTeams")
	if verr := p.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}

	var page models.Page[models.WebsiteWithShare]
	var err error
	if includeTeams {
		page, err = s.Store.GetAllUserWebsitesIncludingTeamAccess(r.Context(), rc.Auth.User.ID, opt)
	} else {
		page, err = s.Store.GetUserWebsites(r.Context(), rc.Auth.User.ID, opt)
	}
	if err != nil {
		log.Printf("list websites: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

// handleCreateWebsite ports POST /api/websites.
func (s *Server) handleCreateWebsite(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	p := rc.Body
	name, okName := p.TrimmedString("name", 1, 100)
	domain, okDomain := p.TrimmedString("domain", 0, 500)
	if okDomain && !validDomain(domain) {
		p.Err().Add("domain", "Invalid")
		okDomain = false
	}
	teamID, hasTeam := p.OptionalString("teamId")
	if hasTeam && !isUUID(teamID) {
		p.Err().Add("teamId", "Invalid UUID")
	}
	id, hasID := p.OptionalString("id")
	if hasID && !isUUID(id) {
		p.Err().Add("id", "Invalid UUID")
	}
	shareID, hasShareID := p.OptionalString("shareId")
	if hasShareID && len(shareID) > 50 {
		p.Err().Add("shareId", "Too big: expected string to have <=50 characters")
	}
	if verr := p.ErrOrNil(); verr != nil || !okName || !okDomain {
		if verr == nil {
			verr = p.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}

	canCreate, err := s.canCreateWebsite(r.Context(), rc.Auth, teamID, hasTeam)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !canCreate {
		httpx.Unauthorized(w, nil)
		return
	}

	if hasID {
		inUse, err := s.isEntityIDInUse(r.Context(), id)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if inUse {
			httpx.BadRequest(w, httpx.ErrorBody{"message": "ID already in use."})
			return
		}
	}

	websiteID := id
	if !hasID || websiteID == "" {
		websiteID = newUUID()
	}
	var teamPtr *string
	if hasTeam && teamID != "" {
		t := teamID
		teamPtr = &t
	}
	var userPtr *string
	if teamPtr == nil {
		u := rc.Auth.User.ID
		userPtr = &u
	}

	created, err := s.Store.CreateWebsite(r.Context(), queries.CreateWebsiteInput{
		ID:        websiteID,
		Name:      name,
		Domain:    domain,
		UserID:    userPtr,
		TeamID:    teamPtr,
		CreatedBy: rc.Auth.User.ID,
	})
	if err != nil {
		log.Printf("create website: %v", err)
		httpx.ServerError(w, "")
		return
	}

	var shareSlug *string
	if hasShareID && shareID != "" {
		share, err := s.Store.CreateShare(r.Context(), models.Share{
			ID:         newUUID(),
			EntityID:   created.ID,
			Name:       created.Name,
			ShareType:  1,
			Slug:       shareID,
			Parameters: []byte(`{"overview":true,"events":true}`),
		})
		if err != nil {
			log.Printf("create website share: %v", err)
			httpx.ServerError(w, "")
			return
		}
		shareSlug = &share.Slug
	}

	out := models.WebsiteWithShare{Website: *created, ShareID: shareSlug}
	httpx.WriteJSON(w, 200, out)
}

// handleGetWebsite ports GET /api/websites/{websiteId}.
func (s *Server) handleGetWebsite(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")

	allowed, err := s.canViewSharedWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}

	website, err := s.Store.GetWebsiteWithShare(r.Context(), websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, website)
}

// handleUpdateWebsite ports POST /api/websites/{websiteId}.
func (s *Server) handleUpdateWebsite(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	p := rc.Body

	var name, domain *string
	if v, present := p.OptionalString("name"); present {
		trimmed := strings.TrimSpace(v)
		if len(trimmed) < 1 || len(trimmed) > 100 {
			p.Err().Add("name", "Too small: expected string to have >=1 characters")
		} else {
			name = &trimmed
		}
	}
	if v, present := p.OptionalString("domain"); present {
		trimmed := strings.TrimSpace(v)
		if !validDomain(trimmed) || len(trimmed) > 500 {
			p.Err().Add("domain", "Invalid")
		} else {
			domain = &trimmed
		}
	}
	shareID, hasShare := p.OptionalString("shareId")
	shareNull := p.Present("shareId") && p.IsNull("shareId")
	var replayConfig map[string]any
	if v, present := p.Object("replayConfig"); present {
		validated, tree := validateReplayConfig(v)
		if tree != nil {
			// zod nests the field errors one level down: replayConfig carries an
			// empty `errors` array plus a `properties` map.
			p.SetFieldError("replayConfig", httpx.FieldError{
				Errors: tree.Errors, Properties: convertTree(tree.Properties),
			})
		} else {
			replayConfig = validated
		}
	}
	replayNull := p.Present("replayConfig") && p.IsNull("replayConfig")
	if verr := p.ErrOrNil(); verr != nil {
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

	current, err := s.Store.GetWebsite(r.Context(), websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if current == nil {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "Website not found."})
		return
	}

	upd := queries.UpdateWebsiteInput{Name: name, Domain: domain}
	if replayConfig != nil || replayNull {
		next := mergeRecorderConfig(current.ReplayConfig, replayConfig, replayNull)
		upd.ReplayConfig = next
		upd.SetReplayConfig = true
		upd.RecorderEnabled = recorderEnabled(next)
	}

	updated, err := s.Store.UpdateWebsite(r.Context(), websiteID, upd)
	if err != nil {
		log.Printf("update website: %v", err)
		httpx.ServerError(w, "")
		return
	}

	if shareNull {
		if err := s.Store.DeleteSharesByEntityID(r.Context(), updated.ID); err != nil {
			httpx.ServerError(w, "")
			return
		}
	}

	var share *models.Share
	if hasShare && shareID != "" {
		created, err := s.Store.CreateShare(r.Context(), models.Share{
			ID:         newUUID(),
			EntityID:   websiteID,
			Name:       updated.Name,
			ShareType:  1,
			Slug:       shareID,
			Parameters: []byte(`{"overview":true,"events":true}`),
		})
		if err != nil {
			if err == queries.ErrNotUnique {
				httpx.BadRequest(w, httpx.ErrorBody{"message": "That share ID is already taken."})
				return
			}
			httpx.ServerError(w, "")
			return
		}
		share = created
	} else {
		share, err = s.Store.GetShareByEntityID(r.Context(), websiteID)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
	}

	out := models.WebsiteWithShare{Website: *updated}
	if share != nil {
		out.ShareID = &share.Slug
	}
	httpx.WriteJSON(w, 200, out)
}

// handleDeleteWebsite ports DELETE /api/websites/{websiteId}.
func (s *Server) handleDeleteWebsite(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")

	allowed, err := s.canDeleteWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}

	if err := s.Store.DeleteWebsite(r.Context(), websiteID, s.Cfg.CloudMode); err != nil {
		log.Printf("delete website: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

func (s *Server) handleRecorder(w http.ResponseWriter, r *http.Request) {
	websiteID := chi.URLParam(r, "websiteId")
	website, err := s.Store.GetWebsite(r.Context(), websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Headers", "Content-Type, x-umami-cache")
	h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	h.Set("Access-Control-Max-Age", s.Cfg.CORSMaxAge)
	h.Set("Cache-Control", "public, max-age=60, stale-while-revalidate=300")

	if website == nil || !website.RecorderEnabled {
		httpx.WriteJSON(w, 200, map[string]any{"enabled": false})
		return
	}
	cfg := parseRecorderConfig(website.ReplayConfig)
	replay := false
	if cfg.ReplayEnabled != nil {
		replay = *cfg.ReplayEnabled
	}
	heatmap := false
	if cfg.HeatmapEnabled != nil {
		heatmap = *cfg.HeatmapEnabled
	}
	httpx.WriteJSON(w, 200, map[string]any{
		"enabled":           true,
		"replayEnabled":     replay,
		"heatmapEnabled":    heatmap,
		"sampleRate":        cfg.SampleRate,
		"heatmapSampleRate": cfg.HeatmapSampleRate,
		"maskLevel":         cfg.MaskLevel,
		"maxDuration":       cfg.MaxDuration,
		"blockSelector":     cfg.BlockSelector,
	})
}

func (s *Server) handleRecorderPreflight(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Headers", "Content-Type, x-umami-cache")
	h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	h.Set("Access-Control-Max-Age", s.Cfg.CORSMaxAge)
	w.WriteHeader(http.StatusNoContent)
}

func validDomain(domain string) bool {
	// src/lib/constants.ts DOMAIN_REGEX
	return validDomainName(domain)
}

func newUUID() string { return uuidNew() }
