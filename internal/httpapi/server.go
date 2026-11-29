// Package httpapi is the HTTP surface: routing, middleware and handlers.
//
// Behaviour parity notes (verified against the reference server):
//   - every /api/* response carries the permissive CORS headers and
//     `Cache-Control: no-cache`;
//   - an unimplemented HTTP method returns 405 with an empty body;
//   - a trailing slash redirects with 308 to the canonical path;
//   - unknown /api/* paths return the JSON not-found envelope (the reference
//     renders its Next 404 HTML page; this difference is intentional and
//     documented in docs/);
//   - validation runs before authentication, so a malformed body yields 400 even
//     without a token.
package httpapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/config"
	"github.com/umami-go/umami/internal/db"
	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/ingest"
	"github.com/umami-go/umami/internal/queries"
)

type Server struct {
	Cfg            *config.Config
	DB             *db.DB
	Store          *queries.Store
	Auth           *auth.Manager
	Router         chi.Router
	collector      *ingest.Collector
	errorCollector *ingest.ErrorCollector
	batcher        *queries.WriteBatcher
	// Frontend proxies page requests to the Next standalone process (stage 6).
	// Nil means no frontend is hosted and unknown paths answer the JSON 404.
	Frontend http.Handler
}

func NewServer(cfg *config.Config, database *db.DB, openapiJSON []byte) *Server {
	secret := auth.NewTokenSecret(cfg.AppSecret)
	store := queries.New(database.Pool)
	s := &Server{
		Cfg:   cfg,
		DB:    database,
		Store: store,
		Auth: &auth.Manager{
			Secret:  secret,
			Store:   store,
			Cloud:   cfg.CloudMode,
			APIKeys: cfg.IsAPIKeyEnabled(),
			APIURL:  "",
		},
	}
	s.initCollectors()
	s.Router = s.routes(openapiJSON)
	return s
}

func (s *Server) routes(openapiJSON []byte) chi.Router {
	r := chi.NewRouter()
	r.Use(httpx.RequestLogger)
	r.Use(s.headersMiddleware)
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		// Page routes belong to Next when a frontend is configured; Go only
		// answers /api/* itself, plus the legacy redirects and the
		// /teams/:id/api/* compat prefix.
		if s.handlePageRequest(w, req) {
			return
		}
		httpx.NotFound(w, nil)
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		// The reference returns 405 with an empty body.
		w.WriteHeader(http.StatusMethodNotAllowed)
	})

	r.Post("/api/send", s.handleSend)
	r.Get("/p/{slug}", s.handlePixel)
	r.Get("/q/{slug}", s.handleLink)
	r.Post("/api/batch", s.handleBatch)
	r.Get("/api/heartbeat", func(w http.ResponseWriter, req *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	// /api/ready is the readiness probe for orchestrators: unlike heartbeat it
	// pings the database, so a container is only routed traffic once migrations
	// are applied and the pool answers. It is not part of the upstream API.
	r.Get("/api/ready", s.handleReady)
	r.Get("/api/scripts/telemetry", s.handleTelemetry)
	if len(openapiJSON) > 0 {
		r.Get("/openapi.json", func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json; charset=UTF-8")
			_, _ = w.Write(openapiJSON)
		})
	}

	r.Route("/api/auth", func(r chi.Router) {
		r.Post("/login", s.handleLogin)
		r.Post("/logout", s.handleLogout)
		r.Post("/verify", s.handleVerify)
		r.Post("/sso", s.handleSSO)
		r.Get("/subscription", s.handleSubscription)
	})

	r.Route("/api/me", func(r chi.Router) {
		r.Get("/", s.handleMe)
		r.Post("/password", s.handleChangePassword)
		r.Get("/api-keys", s.handleListAPIKeys)
		r.Post("/api-keys", s.handleCreateAPIKey)
		r.Delete("/api-keys/{keyId}", s.handleDeleteAPIKey)
		r.Get("/teams", s.handleMeTeams)
		r.Get("/websites", s.handleMeWebsites)
	})

	r.Route("/api/websites", func(r chi.Router) {
		r.Get("/", s.handleListWebsites)
		r.Post("/", s.handleCreateWebsite)
		r.Get("/charts", s.handleWebsiteCharts)
		r.Route("/{websiteId}", func(r chi.Router) {
			r.Get("/", s.handleGetWebsite)
			r.Post("/", s.handleUpdateWebsite)
			r.Delete("/", s.handleDeleteWebsite)
			r.Get("/daterange", s.handleWebsiteDateRange)
			r.Get("/active", s.handleWebsiteActive)
			r.Post("/reset", s.handleWebsiteReset)
			r.Post("/transfer", s.handleWebsiteTransfer)
			r.Get("/recorder", s.handleRecorder)
			r.Options("/recorder", s.handleRecorderPreflight)
			r.Get("/shares", s.handleListWebsiteShares)
			r.Post("/shares", s.handleCreateWebsiteShare)
			r.Get("/stats", s.handleWebsiteStats)
			r.Get("/pageviews", s.handleWebsitePageviews)
			r.Get("/metrics", s.handleWebsiteMetrics)
			r.Get("/metrics/expanded", s.handleWebsiteMetricsExpanded)
			r.Get("/values", s.handleWebsiteValues)
			r.Get("/reports", s.handleWebsiteReportsCompat)
			r.Get("/sessions", s.handleWebsiteSessions)
			r.Get("/sessions/stats", s.handleWebsiteSessionStats)
			r.Get("/events", s.handleWebsiteEvents)
			r.Get("/events/series", s.handleWebsiteEventSeries)
			r.Get("/events/stats", s.handleWebsiteEventStats)
			r.Get("/sessions/weekly", s.handleWebsiteSessionWeekly)
			r.Route("/event-data", func(r chi.Router) {
				r.Get("/", s.handleEventData)
				r.Get("/events", s.handleEventDataEvents)
				r.Get("/fields", s.handleEventDataFields)
				r.Get("/properties", s.handleEventDataProperties)
				r.Get("/stats", s.handleEventDataStats)
				r.Get("/values", s.handleEventDataValues)
				r.Get("/{eventId}", s.handleEventDataByID)
			})
			r.Get("/retention", s.handleRetention)
			r.Get("/journeys", s.handleJourneys)
			r.Get("/breakdown", s.handleBreakdown)
			r.Get("/attribution", s.handleAttribution)
			r.Get("/utm/metrics", s.handleUTMMetrics)
			r.Route("/performance", func(r chi.Router) {
				r.Get("/chart", s.handlePerformanceChart)
				r.Get("/metrics", s.handlePerformanceMetrics)
				r.Get("/stats", s.handlePerformanceStats)
			})
			r.Route("/revenue", func(r chi.Router) {
				r.Get("/chart", s.handleRevenueChart)
				r.Get("/metrics", s.handleRevenueMetrics)
				r.Get("/sessions", s.handleRevenueSessions)
				r.Get("/stats", s.handleRevenueStats)
			})
			r.Route("/funnels", func(r chi.Router) {
				r.Get("/", s.handleListDefinitions("funnel"))
				r.Post("/", s.handleCreateDefinition("funnel"))
				r.Get("/stats", s.handleFunnelStats)
				r.Route("/{funnelId}", func(r chi.Router) {
					r.Get("/", s.handleGetDefinition("funnel"))
					r.Post("/", s.handleUpdateDefinition("funnel"))
					r.Delete("/", s.handleDeleteDefinition("funnel"))
					r.Get("/stats", s.handleSavedFunnelStats)
				})
			})
			r.Route("/goals", func(r chi.Router) {
				r.Get("/", s.handleListDefinitions("goal"))
				r.Post("/", s.handleCreateDefinition("goal"))
				r.Get("/stats", s.handleGoalStats)
				r.Route("/{goalId}", func(r chi.Router) {
					r.Get("/", s.handleGetDefinition("goal"))
					r.Post("/", s.handleUpdateDefinition("goal"))
					r.Delete("/", s.handleDeleteDefinition("goal"))
					r.Get("/stats", s.handleSavedGoalStats)
				})
			})
			r.Route("/session-data-pivot", func(r chi.Router) {
				r.Get("/", s.handleSessionDataPivot)
			})
			r.Route("/session-data", func(r chi.Router) {
				r.Get("/array-series", s.handleSessionDataArraySeries)
				r.Get("/date-series", s.handleSessionDataDateSeries)
				r.Get("/numeric-series", s.handleSessionDataNumericSeries)
				r.Get("/numeric-stats", s.handleSessionDataNumericStats)
				r.Get("/properties", s.handleSessionDataProperties)
				r.Get("/property-series", s.handleSessionDataPropertySeries)
				r.Get("/stats", s.handleSessionDataStats)
				r.Get("/values", s.handleSessionDataValues)
			})
			r.Route("/event-data-pivot", func(r chi.Router) {
				r.Get("/", s.handleEventDataPivot)
				r.Get("/array-series", s.handleEventDataArraySeries)
				r.Get("/date-series", s.handleEventDataDateSeries)
				r.Get("/numeric-series", s.handleEventDataNumericSeries)
				r.Get("/numeric-stats", s.handleEventDataNumericStats)
				r.Get("/property-series", s.handleEventDataPropertySeries)
			})
			r.Route("/annotations", func(r chi.Router) {
				r.Get("/", s.handleListAnnotations)
				r.Post("/", s.handleCreateAnnotation)
				r.Route("/{annotationId}", func(r chi.Router) {
					r.Get("/", s.handleGetAnnotation)
					r.Post("/", s.handleUpdateAnnotation)
					r.Delete("/", s.handleDeleteAnnotation)
				})
			})
			r.Route("/segments", func(r chi.Router) {
				r.Get("/", s.handleListSegments)
				r.Post("/", s.handleCreateSegment)
				r.Route("/{segmentId}", func(r chi.Router) {
					r.Get("/", s.handleGetSegment)
					r.Post("/", s.handleUpdateSegment)
					r.Delete("/", s.handleDeleteSegment)
				})
			})
			r.Get("/export", s.handleWebsiteExport)
			r.Get("/sessions/{sessionId}", s.handleWebsiteSessionDetail)
			r.Delete("/sessions/{sessionId}", s.handleDeleteSession)
			r.Get("/sessions/{sessionId}/activity", s.handleSessionActivity)
			r.Get("/sessions/{sessionId}/properties", s.handleSessionProperties)
			r.Route("/errors", func(r chi.Router) {
				r.Get("/", s.handleErrorIssues)
				r.Get("/stats", s.handleErrorStats)
				r.Get("/values", s.handleErrorValues)
				r.Route("/{issueId}", func(r chi.Router) {
					r.Get("/", s.handleErrorIssue)
					r.Patch("/", s.handleUpdateErrorIssue)
					r.Get("/events", s.handleErrorEvents)
					r.Get("/events/{eventId}", s.handleErrorEvent)
					r.Get("/values", s.handleErrorValues)
				})
			})
		})
	})

	r.Route("/api/boards", func(r chi.Router) {
		r.Get("/", s.handleListBoards)
		r.Post("/", s.handleCreateBoard)
		r.Route("/{boardId}", func(r chi.Router) {
			r.Get("/", s.handleGetBoard)
			r.Post("/", s.handleUpdateBoard)
			r.Delete("/", s.handleDeleteBoard)
			r.Post("/clone", s.handleCloneBoard)
			r.Get("/shares", s.handleListBoardShares)
			r.Post("/shares", s.handleCreateBoardShare)
		})
	})

	r.Route("/api/dashboard", func(r chi.Router) {
		r.Get("/", s.handleGetDashboard)
		r.Post("/", s.handleUpdateDashboard)
	})

	r.Route("/api/share", func(r chi.Router) {
		r.Post("/", s.handleCreateShare)
		r.Get("/{slug}", s.handleShareBySlug)
		r.Get("/id/{shareId}", s.handleGetShare)
		r.Post("/id/{shareId}", s.handleUpdateShare)
		r.Delete("/id/{shareId}", s.handleDeleteShare)
	})

	r.Route("/api/links", func(r chi.Router) {
		r.Get("/", s.handleListLinks)
		r.Post("/", s.handleCreateLink)
		r.Get("/charts", s.handleLinkCharts)
		r.Route("/{linkId}", func(r chi.Router) {
			r.Get("/", s.handleGetLink)
			r.Post("/", s.handleUpdateLink)
			r.Delete("/", s.handleDeleteLink)
			r.Get("/shares", s.handleListLinkShares)
			r.Post("/shares", s.handleCreateLinkShare)
		})
	})

	r.Route("/api/pixels", func(r chi.Router) {
		r.Get("/", s.handleListPixels)
		r.Post("/", s.handleCreatePixel)
		r.Get("/charts", s.handlePixelCharts)
		r.Route("/{pixelId}", func(r chi.Router) {
			r.Get("/", s.handleGetPixel)
			r.Post("/", s.handleUpdatePixel)
			r.Delete("/", s.handleDeletePixel)
			r.Get("/shares", s.handleListPixelShares)
			r.Post("/shares", s.handleCreatePixelShare)
		})
	})

	r.Route("/api/users", func(r chi.Router) {
		r.Post("/", s.handleCreateUser)
		r.Route("/{userId}", func(r chi.Router) {
			r.Get("/", s.handleGetUser)
			r.Post("/", s.handleUpdateUser)
			r.Delete("/", s.handleDeleteUser)
			r.Get("/teams", s.handleUserTeams)
			r.Get("/websites", s.handleUserWebsites)
		})
	})

	r.Route("/api/teams", func(r chi.Router) {
		r.Get("/", s.handleListTeams)
		r.Post("/", s.handleCreateTeam)
		r.Post("/join", s.handleJoinTeam)
		r.Route("/{teamId}", func(r chi.Router) {
			r.Get("/", s.handleGetTeam)
			r.Post("/", s.handleUpdateTeam)
			r.Delete("/", s.handleDeleteTeam)
			r.Get("/users", s.handleListTeamUsers)
			r.Post("/users", s.handleAddTeamUser)
			r.Route("/users/{userId}", func(r chi.Router) {
				r.Get("/", s.handleGetTeamUser)
				r.Post("/", s.handleUpdateTeamUser)
				r.Delete("/", s.handleDeleteTeamUser)
			})
			r.Get("/websites", s.handleTeamWebsites)
			r.Get("/links", s.handleTeamLinks)
			r.Get("/pixels", s.handleTeamPixels)
			r.Get("/boards", s.handleTeamBoards)
		})
	})

	r.Route("/api/admin", func(r chi.Router) {
		r.Get("/users", s.handleAdminUsers)
		r.Get("/teams", s.handleAdminTeams)
		r.Get("/websites", s.handleAdminWebsites)
		r.Post("/2fa/global", s.handleAdminGlobalTwoFactor)
		r.Get("/users/{userId}/2fa", s.handleAdminUserTwoFactor)
		r.Post("/users/{userId}/2fa", s.handleAdminUserTwoFactor)
		r.Delete("/users/{userId}/2fa", s.handleAdminUserTwoFactor)
		r.Post("/teams/{teamId}/2fa", s.handleAdminTeamTwoFactor)
	})

	r.Route("/api/2fa", func(r chi.Router) {
		r.Get("/status", s.handleTwoFactorStatus)
		r.Post("/verify", s.handleTwoFactorVerify)
		r.Post("/setup/initiate", s.handleTwoFactorInitiate)
		r.Post("/setup/confirm", s.handleTwoFactorConfirm)
		r.Post("/setup/cancel", s.handleTwoFactorCancel)
		r.Post("/disable", s.handleTwoFactorDisable)
	})

	// Legacy report API: next.config rewrites /api/reports/:path* to the compat
	// tree, so the public paths below are the compat routes.
	r.Route("/api/reports", func(r chi.Router) {
		r.Get("/", s.handleCompatReportList)
		r.Post("/", s.handleCompatCreateReport)
		// The run routes are registered explicitly per type so they cannot shadow
		// the /{reportId} subrouter.
		for _, reportType := range reportTypes {
			r.Post("/"+reportType, s.handleCompatReportFor(reportType))
		}
		r.Route("/{reportId}", func(r chi.Router) {
			r.Get("/", s.handleCompatGetReport)
			r.Post("/", s.handleCompatUpdateReport)
			r.Delete("/", s.handleCompatDeleteReport)
		})
	})

	// Out-of-scope endpoints the frontend still probes: the recorder config is a
	// documented public endpoint that must answer `{enabled:false}`.
	r.Get("/api/realtime/{websiteId}", s.handleRealtime)
	r.Get("/api/websites/{websiteId}/replays", s.handleReplayList)
	r.Get("/api/websites/{websiteId}/replays/{replayId}", s.handleReplayDetail)
	r.Get("/api/websites/{websiteId}/replays/saved", s.handleSavedReplays)
	r.Get("/api/websites/{websiteId}/replays/saved/{replayId}", s.handleSavedReplayStatus)
	r.Post("/api/websites/{websiteId}/replays/saved/{replayId}", s.handleSaveReplay)
	r.Get("/api/websites/{websiteId}/sessions/{sessionId}/replays", s.handleSessionReplays)
	r.Get("/api/websites/{websiteId}/heatmaps", s.handleHeatmaps)
	r.Post("/api/record", s.handleRecord)
	r.Options("/api/record", s.handleRecorderPreflight)

	return r
}

// headersMiddleware reproduces next.config.ts headers() for /api/* plus the
// global X-DNS-Prefetch-Control / CSP pair.
func (s *Server) headersMiddleware(next http.Handler) http.Handler {
	// The CSP is a constant for the process lifetime; rebuilding it per request
	// showed up as allocation pressure on the send path.
	csp := contentSecurityPolicy(s.Cfg)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-DNS-Prefetch-Control", "on")
		h.Set("Content-Security-Policy", csp)
		if s.Cfg.ForceSSL {
			h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains; preload")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
			h.Set("Access-Control-Allow-Origin", "*")
			h.Set("Access-Control-Allow-Headers", "*")
			h.Set("Access-Control-Allow-Methods", "GET, DELETE, POST, PUT, PATCH, OPTIONS")
			h.Set("Access-Control-Max-Age", s.Cfg.CORSMaxAge)
			h.Set("Cache-Control", "no-cache")
		}

		// Trailing-slash canonicalisation: Next answers 308 to the slashless path.
		if len(r.URL.Path) > 1 && strings.HasSuffix(r.URL.Path, "/") {
			target := strings.TrimRight(r.URL.Path, "/")
			if target == "" {
				target = "/"
			}
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusPermanentRedirect)
			return
		}

		// Next answers OPTIONS on every API route with 204 + CORS headers.
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// contentSecurityPolicy mirrors src/lib/csp.ts.
func contentSecurityPolicy(cfg *config.Config) string {
	connect := "'self' https:"
	if apiURL := ""; apiURL != "" {
		connect += " " + apiURL
	}
	frameAncestors := "'self'"
	return strings.Join([]string{
		"default-src 'self'",
		"img-src 'self' https: data: blob:",
		"script-src 'self' 'unsafe-eval' 'unsafe-inline'",
		"style-src 'self' 'unsafe-inline'",
		"connect-src " + connect,
		"frame-src 'self' http: https:",
		"frame-ancestors " + frameAncestors,
	}, "; ") + ";"
}

// requestContext is the per-request state handlers share: the parsed query, the
// parsed body and the resolved auth.
type requestContext struct {
	Query *httpx.Params
	Body  *httpx.Params
	Auth  *auth.Auth
	Ctx   context.Context
}

func (s *Server) withAuth(w http.ResponseWriter, r *http.Request, allowTwoFactorSetup bool) (*requestContext, bool) {
	authObj, err := s.Auth.CheckAuth(r.Context(), httpAuthRequest{r})
	if err != nil {
		log.Printf("auth: %v", err)
		httpx.ServerError(w, "")
		return nil, false
	}
	if authObj == nil {
		httpx.Unauthorized(w, nil)
		return nil, false
	}
	if authObj.TwoFactorSetupPending && !allowTwoFactorSetup {
		httpx.Forbidden(w, httpx.ErrorBody{
			"code":    "two-factor-error-setup-required",
			"message": "Two-factor authentication setup is required",
		})
		return nil, false
	}
	return &requestContext{Query: httpx.ParamsFromQuery(r.URL.Query()), Auth: authObj, Ctx: r.Context()}, true
}

// withBody parses the JSON body in addition to the query string.
func (s *Server) withBody(w http.ResponseWriter, r *http.Request, allowTwoFactorSetup bool) (*requestContext, bool) {
	rc, ok := s.withAuth(w, r, allowTwoFactorSetup)
	if !ok {
		return nil, false
	}
	rc.Body = httpx.ParamsFromJSON(httpx.ReadJSONBody(r))
	return rc, true
}

// httpAuthRequest adapts *http.Request to the auth package's small interface.
type httpAuthRequest struct{ *http.Request }

func (h httpAuthRequest) Header(name string) string { return h.Request.Header.Get(name) }
func (h httpAuthRequest) Path() string              { return h.Request.URL.Path }

var _ = errors.New
var _ = context.Background
var _ = time.Now

// withBodyNoAuth parses the JSON body without requiring a session. Used by
// /api/auth/login and /api/2fa/verify, which are `skipAuth: true` in the reference.
func withBodyNoAuth(r *http.Request) *requestContext {
	return &requestContext{Body: httpx.ParamsFromJSON(httpx.ReadJSONBody(r))}
}

// Close drains background writers (the ingest write batcher).
func (s *Server) Close() {
	if s.batcher != nil {
		s.batcher.Close()
	}
}
