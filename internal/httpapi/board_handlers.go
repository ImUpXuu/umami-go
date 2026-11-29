package httpapi

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/permissions"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/models"
	"github.com/umami-go/umami/internal/queries"
)

// Board endpoints, ported from
//   src/app/api/boards/{route,[boardId]/route,[boardId]/clone,[boardId]/shares}
// plus the board helpers in src/lib/boards.ts and src/permissions/board.ts.

// boardTypes mirrors BOARD_TYPES.
var boardTypes = map[string]bool{"mixed": true, "website": true, "pixel": true, "link": true, "dashboard": true}

// normalizeBoardType mirrors normalizeBoardType(): "open" is the legacy alias of
// "mixed"; unknown values become "".
func normalizeBoardType(t string) string {
	if t == "open" {
		return "mixed"
	}
	if boardTypes[t] {
		return t
	}
	return ""
}

// boardEntityIDs mirrors getBoardEntityIds(), filtered for a share's audience
// exactly the way the reference does (team boards expose only team-owned
// entities; personal boards expose what the owner can view).
func (s *Server) boardEntityIDs(r *http.Request, board *models.Board) ([]string, []string, []string) {
	params := map[string]any{}
	if len(board.Parameters) > 0 {
		_ = json.Unmarshal(board.Parameters, &params)
	}
	websiteIDs := []string{}
	pixelIDs := []string{}
	linkIDs := []string{}
	addUnique := func(list *[]string, id string) {
		for _, existing := range *list {
			if existing == id {
				return
			}
		}
		*list = append(*list, id)
	}
	if id, ok := params["websiteId"].(string); ok && id != "" {
		addUnique(&websiteIDs, id)
	}
	if id, ok := params["pixelId"].(string); ok && id != "" {
		addUnique(&pixelIDs, id)
	}
	if id, ok := params["linkId"].(string); ok && id != "" {
		addUnique(&linkIDs, id)
	}
	if rows, ok := params["rows"].([]any); ok {
		for _, rawRow := range rows {
			row, ok := rawRow.(map[string]any)
			if !ok {
				continue
			}
			columns, ok := row["columns"].([]any)
			if !ok {
				continue
			}
			for _, rawColumn := range columns {
				column, ok := rawColumn.(map[string]any)
				if !ok {
					continue
				}
				component, ok := column["component"].(map[string]any)
				if !ok {
					continue
				}
				entityType, _ := component["entityType"].(string)
				entityID, _ := component["entityId"].(string)
				if entityID == "" {
					continue
				}
				switch entityType {
				case "website":
					addUnique(&websiteIDs, entityID)
				case "pixel":
					addUnique(&pixelIDs, entityID)
				case "link":
					addUnique(&linkIDs, entityID)
				}
			}
		}
	}
	return websiteIDs, pixelIDs, linkIDs
}

// boardEntityAccess mirrors canViewBoardEntities: every referenced entity must
// be viewable by the caller's own account (share tokens do not count).
func (s *Server) boardEntityAccess(r *http.Request, rc *requestContext, websiteIDs, pixelIDs, linkIDs []string) (bool, error) {
	userOnly := userOnlyAuth(rc.Auth)
	for _, id := range websiteIDs {
		ok, err := s.checker().CanViewWebsite(r.Context(), userOnly, id)
		if err != nil || !ok {
			return false, err
		}
	}
	for _, id := range pixelIDs {
		ok, err := s.checker().CanViewPixel(r.Context(), userOnly, id)
		if err != nil || !ok {
			return false, err
		}
	}
	for _, id := range linkIDs {
		ok, err := s.checker().CanViewLink(r.Context(), userOnly, id)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// userOnlyAuth drops the share token, which is what the board checks do.
func userOnlyAuth(a *auth.Auth) *auth.Auth {
	if a == nil || a.User == nil {
		return &auth.Auth{}
	}
	return &auth.Auth{User: a.User}
}

// boardReportComponentTypes mirrors BOARD_COMPONENT_REPORT_TYPES.
var boardReportComponentTypes = map[string]string{"Funnel": "funnel", "Goal": "goal"}

// hasValidBoardReports mirrors hasValidBoardReports(): every Funnel/Goal
// component that names a report must reference a report of the right type on the
// component's own website.
func (s *Server) hasValidBoardReports(r *http.Request, boardType string, params map[string]any) (bool, error) {
	rows, _ := params["rows"].([]any)
	for _, rawRow := range rows {
		row, ok := rawRow.(map[string]any)
		if !ok {
			continue
		}
		columns, _ := row["columns"].([]any)
		for _, rawColumn := range columns {
			column, ok := rawColumn.(map[string]any)
			if !ok {
				continue
			}
			component, ok := column["component"].(map[string]any)
			if !ok {
				continue
			}
			componentType, _ := component["type"].(string)
			expected, ok := boardReportComponentTypes[componentType]
			if !ok {
				continue
			}
			props, _ := component["props"].(map[string]any)
			rawReportID, present := props["reportId"]
			if !present || rawReportID == nil || rawReportID == "" {
				continue
			}
			reportID, ok := rawReportID.(string)
			if !ok {
				return false, nil
			}
			entityType, entityID := resolvedBoardEntity(boardType, params, component)
			if entityType != "website" || entityID == "" {
				return false, nil
			}
			report, err := s.Store.GetReport(r.Context(), reportID)
			if err != nil {
				return false, err
			}
			if report == nil || report.Type != expected || report.WebsiteID != entityID {
				return false, nil
			}
		}
	}
	return true, nil
}

// resolvedBoardEntity mirrors getResolvedComponentEntity().
func resolvedBoardEntity(boardType string, params map[string]any, component map[string]any) (string, string) {
	switch boardType {
	case "website":
		if id, ok := params["websiteId"].(string); ok && id != "" {
			return "website", id
		}
	case "pixel":
		if id, ok := params["pixelId"].(string); ok && id != "" {
			return "pixel", id
		}
	case "link":
		if id, ok := params["linkId"].(string); ok && id != "" {
			return "link", id
		}
	}
	if entityType, ok := component["entityType"].(string); ok {
		if entityID, ok := component["entityId"].(string); ok && entityID != "" {
			return entityType, entityID
		}
	}
	if id, ok := component["websiteId"].(string); ok && id != "" {
		return "website", id
	}
	return "", ""
}

// handleListBoards ports GET /api/boards.
func (s *Server) handleListBoards(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	opt := listOptionsFrom(rc.Query)
	if verr := rc.Query.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	if !isAllowedBoardSort(opt.OrderBy) {
		opt.OrderBy = ""
	}
	page, err := s.Store.GetUserBoards(r.Context(), rc.Auth.User.ID, opt)
	if err != nil {
		log.Printf("boards: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

// isAllowedBoardSort mirrors sanitizeSortFilters(BOARD_SORT_FIELDS).
func isAllowedBoardSort(orderBy string) bool {
	if orderBy == "" {
		return true
	}
	for _, field := range queries.BoardSortFields {
		if field == orderBy {
			return true
		}
	}
	return false
}

// boardBody reads the create/update body shared by the two routes.
type boardBody struct {
	Type        string
	Name        string
	Description *string
	UserID      *string
	TeamID      *string
	Parameters  map[string]any
	HasParams   bool
}

func (s *Server) parseBoardBody(w http.ResponseWriter, body map[string]any, creating bool) (*boardBody, bool) {
	t := newErrorTree()
	out := &boardBody{}
	if raw, present := body["type"]; present && raw != nil {
		value, ok := raw.(string)
		if !ok {
			t.child("type").Add("Invalid option: expected one of " + quotedChoices([]string{"mixed", "website", "pixel", "link", "open"}))
		} else if creating && value == "dashboard" {
			// `z.enum([...]).or(z.literal('open'))` reports both branches.
			t.child("type").Add("Invalid option: expected one of " + quotedChoices([]string{"mixed", "website", "pixel", "link"}))
			t.child("type").Add(`Invalid input: expected "open"`)
		} else if creating && normalizeBoardType(value) == "" {
			t.child("type").Add("Invalid option: expected one of " + quotedChoices([]string{"mixed", "website", "pixel", "link", "open"}))
		} else if !creating && normalizeBoardType(value) == "" {
			t.child("type").Add("Invalid option: expected one of " + quotedChoices([]string{"dashboard", "mixed", "website", "pixel", "link", "open"}))
		} else {
			out.Type = normalizeBoardType(value)
		}
	}
	name, hasName := body["name"]
	if creating {
		if hasName && name != nil {
			value, ok := name.(string)
			if !ok {
				t.child("name").Add("Invalid input: expected string, received " + jsTypeNameOf(name))
			} else if len([]rune(value)) > 100 {
				t.child("name").Add("Too big: expected string to have <=100 characters")
			} else {
				out.Name = value
			}
		} else {
			t.child("name").Add("Invalid input: expected string, received undefined")
		}
	} else if hasName && name != nil {
		value, ok := name.(string)
		if !ok {
			t.child("name").Add("Invalid input: expected string, received " + jsTypeNameOf(name))
		} else if len([]rune(value)) > 200 {
			t.child("name").Add("Too big: expected string to have <=200 characters")
		} else {
			out.Name = value
		}
	} else {
		out.Name = ""
	}
	if raw, present := body["description"]; present && raw != nil {
		value, ok := raw.(string)
		if !ok {
			t.child("description").Add("Invalid input: expected string, received " + jsTypeNameOf(raw))
		} else if len([]rune(value)) > 500 {
			t.child("description").Add("Too big: expected string to have <=500 characters")
		} else {
			out.Description = &value
		}
	}
	for _, key := range []string{"userId", "teamId"} {
		if raw, present := body[key]; present && raw != nil {
			value, ok := raw.(string)
			if !ok || !isZodUUIDString(value) {
				t.child(key).Add("Invalid UUID")
			} else if key == "userId" {
				out.UserID = &value
			} else {
				out.TeamID = &value
			}
		}
	}
	if raw, present := body["parameters"]; present && raw != nil {
		value, ok := raw.(map[string]any)
		if !ok {
			t.child("parameters").Add("Invalid input: expected object, received " + jsTypeNameOf(raw))
		} else {
			out.Parameters = value
			out.HasParams = true
		}
	}
	if !t.Empty() {
		writeTree(w, t)
		return nil, false
	}
	return out, true
}

// canCreateBoard mirrors canCreateTeamWebsite(auth, teamId) / canCreateWebsite(auth).
func (s *Server) canCreateBoard(r *http.Request, rc *requestContext, teamID *string) (bool, error) {
	if teamID != nil {
		return s.checker().CanCreateTeamWebsite(r.Context(), rc.Auth, *teamID)
	}
	return s.checker().CanCreateWebsite(rc.Auth), nil
}

// handleCreateBoard ports POST /api/boards.
func (s *Server) handleCreateBoard(w http.ResponseWriter, r *http.Request) {
	body := httpx.ReadJSONBody(r)
	if body == nil {
		body = map[string]any{}
	}
	parsed, ok := s.parseBoardBody(w, body, true)
	if !ok {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	canCreate, err := s.canCreateBoard(r, rc, parsed.TeamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !canCreate {
		httpx.Unauthorized(w, nil)
		return
	}
	if parsed.HasParams {
		websiteIDs, pixelIDs, linkIDs := s.boardEntityIDsFromParams(parsed.Type, parsed.Parameters)
		allowed, err := s.boardEntityAccess(r, rc, websiteIDs, pixelIDs, linkIDs)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if !allowed {
			httpx.BadRequest(w, httpx.ErrorBody{"message": "Board contains inaccessible entities."})
			return
		}
		valid, err := s.hasValidBoardReports(r, parsed.Type, parsed.Parameters)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if !valid {
			httpx.BadRequest(w, httpx.ErrorBody{"message": "Board contains invalid saved reports."})
			return
		}
	}
	description := ""
	if parsed.Description != nil {
		description = *parsed.Description
	}
	params := parsed.Parameters
	if params == nil {
		params = map[string]any{}
	}
	raw, err2 := json.Marshal(params)
	if err2 != nil {
		httpx.ServerError(w, "")
		return
	}
	board := models.Board{
		ID: newUUID(), Type: parsed.Type, Name: parsed.Name, Description: description,
		Parameters: raw, TeamID: parsed.TeamID,
	}
	if parsed.TeamID == nil {
		userID := rc.Auth.User.ID
		board.UserID = &userID
	}
	created, err := s.Store.CreateBoard(r.Context(), board)
	if err != nil {
		log.Printf("create board: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, created)
}

// boardEntityIDsFromParams mirrors getBoardEntityIds() over an in-memory board.
func (s *Server) boardEntityIDsFromParams(boardType string, params map[string]any) ([]string, []string, []string) {
	board := models.Board{Type: boardType}
	if params != nil {
		raw, _ := json.Marshal(params)
		board.Parameters = raw
	}
	return s.boardEntityIDs(nil, &board)
}

// handleGetBoard ports GET /api/boards/{boardId}.
func (s *Server) handleGetBoard(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	boardID := chi.URLParam(r, "boardId")
	allowed, err := s.canViewBoard(r, rc, boardID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	board, err := s.Store.GetBoard(r.Context(), boardID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, board)
}

// canViewBoard / canUpdateBoard / canDeleteBoard mirror src/permissions/board.ts.
func (s *Server) canViewBoard(r *http.Request, rc *requestContext, boardID string) (bool, error) {
	if rc.Auth.User != nil && rc.Auth.User.Role == "admin" {
		return true, nil
	}
	if rc.Auth.ShareToken != nil && rc.Auth.ShareToken.BoardID == boardID {
		return true, nil
	}
	if rc.Auth.User == nil {
		return false, nil
	}
	board, err := s.Store.GetBoard(r.Context(), boardID)
	if err != nil || board == nil {
		return false, err
	}
	return s.boardMember(r, rc, board, "view")
}

func (s *Server) boardMember(r *http.Request, rc *requestContext, board *models.Board, mode string) (bool, error) {
	if board.UserID != nil {
		return rc.Auth.User.ID == *board.UserID, nil
	}
	if board.TeamID != nil {
		tu, err := s.Store.GetTeamUser(r.Context(), *board.TeamID, rc.Auth.User.ID)
		if err != nil || tu == nil {
			return false, err
		}
		if mode == "view" {
			return true, nil
		}
		perm := permissions.PermWebsiteUpdate
		if mode == "delete" {
			perm = permissions.PermWebsiteDelete
		}
		return permissions.HasPermission(tu.Role, perm), nil
	}
	return false, nil
}

// handleUpdateBoard ports POST /api/boards/{boardId}.
func (s *Server) handleUpdateBoard(w http.ResponseWriter, r *http.Request) {
	body := httpx.ReadJSONBody(r)
	if body == nil {
		body = map[string]any{}
	}
	parsed, ok := s.parseBoardBody(w, body, false)
	if !ok {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	boardID := chi.URLParam(r, "boardId")
	board, err := s.Store.GetBoard(r.Context(), boardID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	allowed, err := s.canUpdateBoard(r, rc, board)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	if board == nil {
		httpx.Unauthorized(w, nil)
		return
	}
	if parsed.Type != "" || parsed.HasParams {
		nextType := parsed.Type
		if nextType == "" {
			nextType = board.Type
		}
		nextParams := parsed.Parameters
		if !parsed.HasParams {
			nextParams = map[string]any{}
			_ = json.Unmarshal(board.Parameters, &nextParams)
		}
		websiteIDs, pixelIDs, linkIDs := s.boardEntityIDsFromParams(nextType, nextParams)
		allowed, err := s.boardEntityAccess(r, rc, websiteIDs, pixelIDs, linkIDs)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if !allowed {
			httpx.BadRequest(w, httpx.ErrorBody{"message": "Board contains inaccessible entities."})
			return
		}
		valid, err := s.hasValidBoardReports(r, nextType, nextParams)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if !valid {
			httpx.BadRequest(w, httpx.ErrorBody{"message": "Board contains invalid saved reports."})
			return
		}
	}
	var boardType *string
	if parsed.Type != "" {
		boardType = &parsed.Type
	}
	var name *string
	if parsed.Name != "" {
		name = &parsed.Name
	}
	var params []byte
	if parsed.HasParams {
		params, _ = json.Marshal(parsed.Parameters)
	}
	updated, err := s.Store.UpdateBoardWithType(r.Context(), boardID, boardType, name,
		parsed.Description, params)
	if err != nil {
		log.Printf("update board: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, updated)
}

// handleDeleteBoard ports DELETE /api/boards/{boardId}.
func (s *Server) handleDeleteBoard(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	boardID := chi.URLParam(r, "boardId")
	board, err := s.Store.GetBoard(r.Context(), boardID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	allowed, err := s.canDeleteBoard(r, rc, board)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	if err := s.Store.DeleteBoard(r.Context(), boardID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

// handleCloneBoard ports POST /api/boards/{boardId}/clone.
func (s *Server) handleCloneBoard(w http.ResponseWriter, r *http.Request) {
	body := httpx.ReadJSONBody(r)
	if body == nil {
		body = map[string]any{}
	}
	t := newErrorTree()
	name := ""
	var namePtr *string
	if raw, present := body["name"]; present && raw != nil {
		value, ok := raw.(string)
		if !ok {
			t.child("name").Add("Invalid input: expected string, received " + jsTypeNameOf(raw))
		} else if len([]rune(value)) > 200 {
			t.child("name").Add("Too big: expected string to have <=200 characters")
		} else {
			name, namePtr = value, &value
		}
	}
	var description *string
	if raw, present := body["description"]; present && raw != nil {
		value, ok := raw.(string)
		if !ok {
			t.child("description").Add("Invalid input: expected string, received " + jsTypeNameOf(raw))
		} else if len([]rune(value)) > 500 {
			t.child("description").Add("Too big: expected string to have <=500 characters")
		} else {
			description = &value
		}
	}
	var paramsOverride map[string]any
	if raw, present := body["parameters"]; present && raw != nil {
		value, ok := raw.(map[string]any)
		if !ok {
			t.child("parameters").Add("Invalid input: expected object, received " + jsTypeNameOf(raw))
		} else {
			paramsOverride = value
		}
	}
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	boardID := chi.URLParam(r, "boardId")
	source, err := s.Store.GetBoard(r.Context(), boardID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	allowed, err := s.canUpdateBoard(r, rc, source)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	if source == nil {
		httpx.Unauthorized(w, nil)
		return
	}
	sourceType := normalizeBoardType(source.Type)
	if sourceType == "" || sourceType == "dashboard" {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "Board cannot be cloned."})
		return
	}
	canCreate, err := s.canCreateBoard(r, rc, source.TeamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !canCreate {
		httpx.Unauthorized(w, nil)
		return
	}
	params := paramsOverride
	if params == nil {
		params = map[string]any{}
		_ = json.Unmarshal(source.Parameters, &params)
	}
	websiteIDs, pixelIDs, linkIDs := s.boardEntityIDsFromParams(sourceType, params)
	allowed, err = s.boardEntityAccess(r, rc, websiteIDs, pixelIDs, linkIDs)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "Board contains inaccessible entities."})
		return
	}
	sanitized, err := s.stripInvalidBoardReports(r, sourceType, params)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	valid, err := s.hasValidBoardReports(r, sourceType, sanitized)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !valid {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "Board contains invalid saved reports."})
		return
	}
	newName := name
	if namePtr == nil {
		newName = source.Name
	}
	newDescription := source.Description
	if description != nil {
		newDescription = *description
	}
	raw, _ := json.Marshal(sanitized)
	board := models.Board{
		ID: newUUID(), Type: sourceType, Name: newName, Description: newDescription,
		Parameters: raw, TeamID: source.TeamID,
	}
	if source.TeamID == nil {
		userID := rc.Auth.User.ID
		if source.UserID != nil {
			userID = *source.UserID
		}
		board.UserID = &userID
	}
	created, err := s.Store.CreateBoard(r.Context(), board)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, created)
}

// stripInvalidBoardReports mirrors stripInvalidBoardReports(): drop a component's
// reportId when the report no longer resolves.
func (s *Server) stripInvalidBoardReports(r *http.Request, boardType string, params map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for key, value := range params {
		out[key] = value
	}
	rows, ok := params["rows"].([]any)
	if !ok {
		return out, nil
	}
	newRows := make([]any, 0, len(rows))
	for _, rawRow := range rows {
		row, ok := rawRow.(map[string]any)
		if !ok {
			newRows = append(newRows, rawRow)
			continue
		}
		columns, _ := row["columns"].([]any)
		newColumns := make([]any, 0, len(columns))
		for _, rawColumn := range columns {
			column, ok := rawColumn.(map[string]any)
			if !ok {
				newColumns = append(newColumns, rawColumn)
				continue
			}
			component, ok := column["component"].(map[string]any)
			if !ok {
				newColumns = append(newColumns, column)
				continue
			}
			props, _ := component["props"].(map[string]any)
			rawReportID, present := props["reportId"]
			reportID, isString := rawReportID.(string)
			if !present || rawReportID == nil || rawReportID == "" || (isString && reportID != "") {
				if !isString || reportID == "" {
					newColumns = append(newColumns, column)
					continue
				}
			}
			componentType, _ := component["type"].(string)
			expected, expects := boardReportComponentTypes[componentType]
			if !expects {
				newColumns = append(newColumns, column)
				continue
			}
			entityType, entityID := resolvedBoardEntity(boardType, params, component)
			valid := false
			if entityType == "website" && entityID != "" {
				report, err := s.Store.GetReport(r.Context(), reportID)
				if err != nil {
					return nil, err
				}
				valid = report != nil && report.Type == expected && report.WebsiteID == entityID
			}
			if valid {
				newColumns = append(newColumns, column)
				continue
			}
			nextProps := map[string]any{}
			for key, value := range props {
				if key != "reportId" {
					nextProps[key] = value
				}
			}
			nextComponent := map[string]any{}
			for key, value := range component {
				nextComponent[key] = value
			}
			if len(nextProps) > 0 {
				nextComponent["props"] = nextProps
			} else {
				delete(nextComponent, "props")
			}
			nextColumn := map[string]any{}
			for key, value := range column {
				nextColumn[key] = value
			}
			nextColumn["component"] = nextComponent
			newColumns = append(newColumns, nextColumn)
		}
		nextRow := map[string]any{}
		for key, value := range row {
			nextRow[key] = value
		}
		nextRow["columns"] = newColumns
		newRows = append(newRows, nextRow)
	}
	out["rows"] = newRows
	return out, nil
}

// canUpdateBoard / canDeleteBoard take the already-loaded board.
func (s *Server) canUpdateBoard(r *http.Request, rc *requestContext, board *models.Board) (bool, error) {
	if rc.Auth.User == nil {
		return false, nil
	}
	if rc.Auth.User.Role == "admin" {
		return true, nil
	}
	if board == nil {
		return false, nil
	}
	return s.boardMember(r, rc, board, "update")
}

func (s *Server) canDeleteBoard(r *http.Request, rc *requestContext, board *models.Board) (bool, error) {
	if rc.Auth.User == nil {
		return false, nil
	}
	if rc.Auth.User.Role == "admin" {
		return true, nil
	}
	if board == nil {
		return false, nil
	}
	return s.boardMember(r, rc, board, "delete")
}

// handleListBoardShares ports GET /api/boards/{boardId}/shares.
func (s *Server) handleListBoardShares(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	boardID := chi.URLParam(r, "boardId")
	allowed, err := s.canViewBoard(r, rc, boardID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	opt := listOptionsFrom(rc.Query)
	page, err := s.Store.GetSharesByEntityID(r.Context(), boardID, opt)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

// handleCreateBoardShare ports POST /api/boards/{boardId}/shares.
func (s *Server) handleCreateBoardShare(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	name, okName := rc.Body.TrimmedString("name", 0, 200)
	params, _ := rc.Body.Object("parameters")
	if verr := rc.Body.ErrOrNil(); verr != nil || !okName {
		if verr == nil {
			verr = rc.Body.Err()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	boardID := chi.URLParam(r, "boardId")
	board, err := s.Store.GetBoard(r.Context(), boardID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	allowed, err := s.canUpdateBoard(r, rc, board)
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
		ID: newUUID(), EntityID: boardID, ShareType: 4, Name: name,
		Slug: randomString(16), Parameters: raw,
	})
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, share)
}

var _ = strings.TrimSpace
