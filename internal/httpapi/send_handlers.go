package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/ingest"
	"github.com/umami-go/umami/internal/queries"
)

// handleSend ports POST /api/send. Validation mirrors
// src/app/api/send/request-schema.ts message for message.
func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		httpx.BadRequest(w, nil)
		return
	}
	var body any
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			body = nil
		}
	}
	s.processSend(w, r, body, raw)
}

// processSend runs one decoded body through the send pipeline. /api/batch reuses
// it, exactly as the reference re-invokes send.POST.
func (s *Server) processSend(w http.ResponseWriter, r *http.Request, body any, raw []byte) {
	collection, tree := ingest.ValidateCollection(body)
	if tree != nil {
		writeSendValidation(w, tree)
		return
	}

	if collection.Type == "error" {
		s.handleCollectError(w, r, collection.Error, raw)
		return
	}

	result, err := s.collector.Collect(r.Context(), r, ingest.Request{
		Type:         collection.Type,
		PayloadValue: &collection.Payload,
		CacheHeader:  r.Header.Get("x-umami-cache"),
	})
	switch {
	case err == nil:
		httpx.WriteJSON(w, http.StatusOK, result)
	case errors.Is(err, ingest.ErrBot):
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"beep": "boop"})
	case errors.Is(err, ingest.ErrForbidden):
		httpx.Forbidden(w, nil)
	case errors.Is(err, ingest.ErrWebsiteNotFound):
		httpx.BadRequest(w, httpx.ErrorBody{"message": "Website not found."})
	default:
		log.Printf("send: %v", err)
		httpx.ServerError(w, "")
	}
}

// writeSendValidation renders a treeified error the way zod does: `errors` is
// always present and `properties` only when there are field issues.
func writeSendValidation(w http.ResponseWriter, tree *ingest.ErrTree) {
	extra := httpx.ErrorBody{"errors": tree.Errors}
	if props := tree.Prune().Properties; len(props) > 0 {
		extra["properties"] = props
	}
	httpx.BadRequest(w, extra)
}

// handleCollectError ports collectError()'s response shaping.
func (s *Server) handleCollectError(w http.ResponseWriter, r *http.Request, payload *ingest.ErrorPayload, raw []byte) {
	// collectError() wraps its responses with withCorsHeaders(); in the running
	// server the next.config.ts /api/* headers win for the allow-* values (they
	// overwrite the route's own), so only the extra expose header survives.
	w.Header().Set("Access-Control-Expose-Headers", "Retry-After")

	result, err := s.errorCollector.CollectError(r.Context(), &ingest.ErrorRequest{
		Header:     r.Header,
		Body:       raw,
		RemoteAddr: r.RemoteAddr,
	}, payload)
	if err != nil {
		var failure *ingest.ErrorFailure
		if errors.As(err, &failure) {
			switch failure.Kind {
			case ingest.ErrorOversized:
				httpx.PayloadTooLarge(w, httpx.ErrorBody{"maxBytes": 48000})
				return
			case ingest.ErrorThrottled:
				w.Header().Set("Retry-After", "60")
				httpx.WriteJSON(w, http.StatusTooManyRequests, map[string]any{
					"error": httpx.ErrorBody{
						"message": "Error quota exceeded.", "code": "rate-limited", "status": 429,
					},
				})
				return
			case ingest.ErrorBlocked:
				if errors.Is(failure.Err, ingest.ErrBot) {
					httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": false, "reason": "bot"})
					return
				}
				httpx.Forbidden(w, nil)
				return
			case ingest.ErrorInvalid:
				switch {
				case errors.Is(failure.Err, ingest.ErrWebsiteNotFound):
					httpx.BadRequest(w, httpx.ErrorBody{"message": "Website not found."})
				case errors.Is(failure.Err, ingest.ErrErrorTimestamp):
					httpx.BadRequest(w, httpx.ErrorBody{"message": "Error timestamp is out of range."})
				case errors.Is(failure.Err, ingest.ErrInvalidSessionToken):
					httpx.BadRequest(w, httpx.ErrorBody{"message": "Invalid session token."})
				default:
					httpx.BadRequest(w, nil)
				}
				return
			}
		}
		log.Printf("collectError: %v", err)
		// collect.ts's catch-all: the message is fixed so payload data never leaks.
		httpx.ServerError(w, "Error collection failed.")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, result)
}

// handleBatch ports POST /api/batch: up to 500 send bodies, each processed
// independently, with per-item failures reported inline.
func (s *Server) handleBatch(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	var body any
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	tree, items := ingest.ValidateBatch(body)
	if tree != nil {
		extra := httpx.ErrorBody{"errors": tree.Errors}
		if node, ok := tree.Properties["items"]; ok {
			extra["items"] = node.Properties
		} else if len(tree.Prune().Properties) > 0 {
			extra["properties"] = tree.Properties
		}
		httpx.BadRequest(w, extra)
		return
	}

	details := []map[string]any{}
	processed := 0
	var cache any
	for index, item := range items {
		itemRaw, _ := json.Marshal(item)
		rec := &sendRecorder{header: http.Header{}}
		s.processSend(rec, r, item, itemRaw)
		if rec.status != http.StatusOK {
			var parsed any
			if err := json.Unmarshal(rec.body.Bytes(), &parsed); err == nil {
				details = append(details, map[string]any{"index": index, "response": parsed})
			} else {
				details = append(details, map[string]any{"index": index, "response": rec.body.String()})
			}
			continue
		}
		processed++
		if cache == nil {
			var ok map[string]any
			if err := json.Unmarshal(rec.body.Bytes(), &ok); err == nil {
				if c, exists := ok["cache"]; exists {
					cache = c
				}
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"size":      len(items),
		"processed": processed,
		"errors":    len(details),
		"details":   details,
		"cache":     cache,
	})
}

// sendRecorder captures one send response for /api/batch.
type sendRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (s *sendRecorder) Header() http.Header { return s.header }

func (s *sendRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
}

func (s *sendRecorder) Write(p []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.body.Write(p)
}

// handlePixel ports GET /p/{slug}: resolve the pixel, ingest a synthetic event,
// and answer the 1x1 GIF.
func (s *Server) handlePixel(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	pixel, err := s.Store.FindPixelBySlug(r.Context(), slug)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if pixel == nil {
		httpx.NotFound(w, nil)
		return
	}
	s.collectSynthesized(r, map[string]any{"pixel": pixel.ID})
	h := w.Header()
	h.Set("Content-Type", "image/gif")
	h.Set("Content-Length", strconv.Itoa(len(transparentGIF)))
	h.Set("Cache-Control", "no-cache, no-store, must-revalidate")
	h.Set("Pragma", "no-cache")
	h.Set("Expires", "0")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(transparentGIF)
}

// handleLink ports GET /q/{slug}: record the click and 307 to the target.
func (s *Server) handleLink(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	link, err := s.Store.FindLinkBySlug(r.Context(), slug)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if link == nil {
		httpx.NotFound(w, nil)
		return
	}
	// Links saved before the API validated URLs may be relative; the reference
	// refuses to redirect (and record) those.
	if !ingest.IsValidAbsoluteURL(link.URL) {
		httpx.NotFound(w, nil)
		return
	}
	s.collectSynthesized(r, map[string]any{"link": link.ID})
	http.Redirect(w, r, link.URL, http.StatusTemporaryRedirect)
}

// collectSynthesized builds the payload the p/q routes hand to send.POST and
// runs it. Errors are logged only: the reference ignores the send response.
func (s *Server) collectSynthesized(r *http.Request, source map[string]any) {
	payload := map[string]any{"url": requestURL(r)}
	if ref := r.Header.Get("referer"); ref != "" {
		payload["referrer"] = ref
	}
	for k, v := range source {
		payload[k] = v
	}
	// Request.Payload is the inner payload object (the reference re-POSTs the
	// whole envelope through send.POST; the collector takes the part it needs).
	b, _ := json.Marshal(payload)
	if _, err := s.collector.Collect(r.Context(), r, ingest.Request{Type: "event", Payload: b}); err != nil {
		log.Printf("p/q ingest: %v", err)
	}
}

// loopbackHostRe mirrors Next's NextURL: in App Router handlers `request.url`
// rewrites a loopback hostname to "localhost" (`127.0.0.1`, `127.x.y.z`,
// `[::1]`), which is why the reference records hostname "localhost" for the
// p/q routes even when it is reached over 127.0.0.1.
var loopbackHostRe = regexp.MustCompile(`^(?:127(?:\.(?:25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)){3}|\[::1\]|localhost)$`)

// requestURL rebuilds `request.url` (absolute, including query) for the
// synthesised payload.
func requestURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "localhost"
	}
	hostname, port := host, ""
	if h, p, err := net.SplitHostPort(host); err == nil {
		hostname, port = h, p
	}
	if loopbackHostRe.MatchString(hostname) {
		hostname = "localhost"
	}
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	} else {
		host = hostname
	}
	u := url.URL{Scheme: scheme, Host: host, Path: r.URL.Path, RawQuery: r.URL.RawQuery}
	return u.String()
}

// noPadBase64 decodes what Node's Buffer.from(s, 'base64') accepts: missing
// padding is tolerated, and a trailing 2- or 3-character group still yields its
// bytes (Node is lenient; encoding/base64's RawStdEncoding is exactly that).
func noPadBase64(s string) []byte {
	out, _ := base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
	return out
}

// transparentGIF is the 1x1 GIF the pixel endpoint returns. The reference base64
// is unpadded, so the decoder must accept it verbatim (43 bytes including the
// 0x3b trailer).
var transparentGIF = noPadBase64("R0lGODlhAQABAIAAAP///wAAACH5BAEAAAAALAAAAAABAAEAAAICRAEAOw")

// initCollectors wires the two collectors from the environment.
func (s *Server) initCollectors() {
	ingest.SetSessionSecretHash(s.Auth.Secret.Derived())
	s.collector = &ingest.Collector{
		Store:            s.Store,
		Secret:           s.Auth.Secret,
		SaltRotation:     getenv("SALT_ROTATION"),
		EnableClientSalt: getenv("ENABLE_CLIENT_SALT") != "",
		// The reference tests `!process.env.DISABLE_BOT_CHECK`, so *any* non-empty
		// value (including "0") disables the gate; cfg.DisableBotCheck parses
		// flags instead, which would treat "0" as off.
		DisableBotCheck:     getenv("DISABLE_BOT_CHECK") != "",
		CloudMode:           s.Cfg.CloudMode,
		SkipLocationHeaders: getenv("SKIP_LOCATION_HEADERS") != "",
		TrustedProxies:      s.Cfg.TrustedProxies,
		ClientIPHeader:      s.Cfg.ClientIPHeader,
		IgnoreIP:            getenv("IGNORE_IP"),
		RemoveTrailingSlash: getenv("REMOVE_TRAILING_SLASH") != "",
		GeoDBPath:           getenv("GEOLITE_DB_PATH"),
		GeoLookup:           s.geoLookupOnce(getenv("GEOLITE_DB_PATH")),
	}
	// Ingest website-existence cache: removes one GetWebsite per first request
	// of a visit; a create/delete is picked up within the TTL.
	s.collector.WebsiteLookup = newWebsiteExistsCache(s.Store, 5*time.Second, 4096).exists

	// Batching flushers: enough to keep the fsync pipeline full without
	// oversubscribing the pool. Counters are per flusher; each batch is one tx.
	if n := batcherFlushers(); n > 0 {
		s.batcher = queries.NewWriteBatcher(s.Store, n)
		s.collector.Batcher = s.batcher
	}
	s.errorCollector = &ingest.ErrorCollector{
		Store:           s.Store,
		Secret:          s.Auth.Secret,
		Events:          s.collector,
		ErrorsPerMinute: getenv("ERRORS_PER_MINUTE"),
	}
}

var _ = strings.TrimSpace

// geoLookupOnce builds the process-wide GeoLite2 lookup closure once at startup.
// An empty path or an unreadable file leaves DetectLocation on its no-database
// path (public IP -> 500), which is the reference behaviour without the file.
func (s *Server) geoLookupOnce(path string) func(string) (ingest.Location, bool) {
	if path == "" {
		return nil
	}
	reader := ingest.NewMMDBReader(path)
	if err := reader.Verify(); err != nil {
		log.Printf("geolite2: cannot open %s: %v (continuing without geo)", path, err)
		return nil
	}
	log.Printf("geolite2: loaded %s", path)
	return func(ip string) (ingest.Location, bool) {
		loc, found, err := reader.Lookup(ip)
		if err != nil {
			return ingest.Location{}, false
		}
		return loc, found
	}
}

// batcherFlushers reads UMAMI_WRITE_BATCHERS (default 4; 0 disables batching and
// falls back to one transaction per request).
func batcherFlushers() int {
	v := strings.TrimSpace(getenv("UMAMI_WRITE_BATCHERS"))
	if v == "" {
		return 4
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 4
	}
	return n
}
