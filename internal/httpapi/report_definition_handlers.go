package httpapi

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
)

// Funnel / goal definitions, ported from
//   src/app/api/websites/[websiteId]/{funnels,goals}/**  and the shared
//   src/queries/prisma/report.ts.
//
// The list schema is definitionListSchema ({page,pageSize,search}) and the body
// schema is funnelDefinitionSchema / goalDefinitionSchema; both funnel and goal
// use the same Report table, keyed by `type`.

// definitionListOpts mirrors definitionListSchema.
type definitionListParams struct {
	Page     int
	PageSize int
	Search   string
}

func validateDefinitionList(vals url.Values) (definitionListParams, errorTree) {
	t := newErrorTree()
	p := definitionListParams{}
	p.Page = positiveInt(t, vals, "page")
	p.PageSize = positiveInt(t, vals, "pageSize")
	p.Search = optionalString(t, vals, "search", 0)
	return p, t
}

// definitionHead validates the name/description pair both schemas share.
func definitionHead(t errorTree, body map[string]any) (string, string) {
	name := ""
	if v, present := body["name"]; present && v != nil {
		if s, ok := v.(string); ok {
			switch {
			case len([]rune(s)) < 1:
				t.child("name").Add("Too small: expected string to have >=1 characters")
			case len([]rune(s)) > 200:
				t.child("name").Add("Too big: expected string to have <=200 characters")
			default:
				name = s
			}
		} else {
			t.child("name").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
		}
	} else {
		t.child("name").Add("Invalid input: expected string, received undefined")
	}
	description := ""
	if v, present := body["description"]; present && v != nil {
		if s, ok := v.(string); ok {
			if len([]rune(s)) > 500 {
				t.child("description").Add("Too big: expected string to have <=500 characters")
			} else {
				description = s
			}
		} else {
			t.child("description").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
		}
	}
	return name, description
}

// funnelBody validates funnelDefinitionSchema (name/description/parameters).
func funnelBody(t errorTree, body map[string]any) (string, string, []byte, bool) {
	name, description := definitionHead(t, body)
	parameters := []byte("{}")
	raw, present := body["parameters"]
	if !present || raw == nil {
		t.child("parameters").Add("Invalid input: expected object, received undefined")
		if present {
			t.child("parameters").Errors = []string{"Invalid input: expected object, received null"}
		}
	} else if obj, ok := raw.(map[string]any); ok {
		if cleaned := validateFunnelParameters(t.child("parameters"), obj); cleaned != nil {
			parameters = cleaned
		}
	} else {
		t.child("parameters").Add("Invalid input: expected object, received " + jsTypeNameOf(raw))
	}
	return name, description, parameters, t.Empty()
}

// validateFunnelParameters mirrors funnelParametersSchema (window + 2..8 steps).
func validateFunnelParameters(t errorTree, obj map[string]any) []byte {
	out := map[string]any{}
	if v, present := obj["window"]; present && v != nil {
		if f, ok := v.(float64); ok && f > 0 {
			out["window"] = f
		} else {
			t.child("window").Add("Too small: expected number to be >0")
		}
	} else {
		t.child("window").Add("Invalid input: expected number, received undefined")
	}
	raw, present := obj["steps"]
	if !present || raw == nil {
		t.child("steps").Add("Invalid input: expected array, received undefined")
	} else if arr, ok := raw.([]any); ok {
		switch {
		case len(arr) < 2:
			t.child("steps").Add("Too small: expected array to have >=2 items")
		case len(arr) > 8:
			t.child("steps").Add("Too big: expected array to have <=8 items")
		default:
			steps := make([]any, 0, len(arr))
			for _, item := range arr {
				node := t.child("steps").child("items")
				m, ok := item.(map[string]any)
				if !ok {
					node.Add("Invalid input: expected object, received " + jsTypeNameOf(item))
					continue
				}
				step := map[string]any{}
				if v := requiredBodyEnum(node, m, "type", []string{"path", "event"}); v != "" {
					step["type"] = v
				}
				if v, present := m["value"]; present && v != nil {
					if s, ok := v.(string); ok {
						step["value"] = s
					} else {
						node.child("value").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
					}
				} else {
					node.child("value").Add("Invalid input: expected string, received undefined")
				}
				if rawFilters, present := m["filters"]; present && rawFilters != nil {
					filters, ok := rawFilters.([]any)
					if !ok {
						node.child("filters").Add("Invalid input: expected array, received " + jsTypeNameOf(rawFilters))
					} else {
						cleaned := make([]any, 0, len(filters))
						for _, f := range filters {
							fn := node.child("filters").child("items")
							fm, ok := f.(map[string]any)
							if !ok {
								fn.Add("Invalid input: expected object, received " + jsTypeNameOf(f))
								continue
							}
							entry := map[string]any{}
							if v, present := fm["property"]; present && v != nil {
								if s, ok := v.(string); ok {
									if len(s) < 1 {
										fn.child("property").Add("Too small: expected string to have >=1 characters")
									} else {
										entry["property"] = s
									}
								}
							} else {
								fn.child("property").Add("Invalid input: expected string, received undefined")
							}
							if v := requiredBodyEnum(fn, fm, "operator",
								[]string{"eq", "neq", "c", "dnc"}); v != "" {
								entry["operator"] = v
							}
							if v, present := fm["value"]; present && v != nil {
								if s, ok := v.(string); ok {
									entry["value"] = s
								}
							} else {
								fn.child("value").Add("Invalid input: expected string, received undefined")
							}
							cleaned = append(cleaned, entry)
						}
						step["filters"] = cleaned
					}
				}
				steps = append(steps, step)
			}
			out["steps"] = steps
		}
	} else {
		t.child("steps").Add("Invalid input: expected array, received " + jsTypeNameOf(raw))
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil
	}
	return encoded
}

// goalBody validates goalDefinitionSchema (parameters: {type, value}).
func goalBody(t errorTree, body map[string]any) (string, string, []byte, bool) {
	name, description := definitionHead(t, body)
	parameters := []byte("{}")
	if raw, present := body["parameters"]; present && raw != nil {
		if obj, ok := raw.(map[string]any); ok {
			out := map[string]any{}
			if v := requiredBodyEnum(t.child("parameters"), obj, "type",
				[]string{"path", "event"}); v != "" {
				out["type"] = v
			}
			if v, present := obj["value"]; present && v != nil {
				if s, ok := v.(string); ok {
					out["value"] = s
				} else {
					t.child("parameters").child("value").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
				}
			} else {
				t.child("parameters").child("value").Add("Invalid input: expected string, received undefined")
			}
			if encoded, err := json.Marshal(out); err == nil {
				parameters = encoded
			}
		} else {
			t.child("parameters").Add("Invalid input: expected object, received " + jsTypeNameOf(raw))
		}
	} else {
		t.child("parameters").Add("Invalid input: expected object, received undefined")
	}
	return name, description, parameters, t.Empty()
}

// requiredBodyEnum validates a required enum over a JSON body object.
func requiredBodyEnum(t errorTree, body map[string]any, key string, values []string) string {
	v, present := body[key]
	if !present || v == nil {
		t.child(key).Add("Invalid option: expected one of " + quotedChoices(values))
		return ""
	}
	s, ok := v.(string)
	if !ok {
		t.child(key).Add("Invalid option: expected one of " + quotedChoices(values))
		return ""
	}
	for _, allowed := range values {
		if s == allowed {
			return s
		}
	}
	t.child(key).Add("Invalid option: expected one of " + quotedChoices(values))
	return ""
}

// handleListDefinitions ports GET /{funnels,goals}.
func (s *Server) handleListDefinitions(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, t := validateDefinitionList(r.URL.Query())
		if !t.Empty() {
			writeTree(w, t)
			return
		}
		rc, ok := s.withAuth(w, r, false)
		if !ok {
			return
		}
		websiteID := chi.URLParam(r, "websiteId")
		allowed, err := s.checker().CanViewWebsiteSection(r.Context(), rc.Auth, websiteID, kind+"s")
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if !allowed {
			httpx.Unauthorized(w, nil)
			return
		}
		opt := queriesListOptions{Page: 1, PageSize: 20, Search: p.Search}
		if p.Page > 0 {
			opt.Page = p.Page
		}
		if p.PageSize > 0 {
			opt.PageSize = p.PageSize
		}
		page, err := s.Store.WebsiteReports(r.Context(), websiteID, kind, opt)
		if err != nil {
			log.Printf("%ss: %v", kind, err)
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, page)
	}
}
