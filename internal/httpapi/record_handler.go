package httpapi

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"log"
	"math"
	"net/http"
	"sort"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/ingest"
	"github.com/umami-go/umami/internal/queries"
)

const maxRecordBytes = 1000000

// handleRecord ports POST /api/record (session replay + heatmap ingestion). The
// feature is out of scope but the endpoint is part of the seed path and the
// upstream collection tests, so the storage side is implemented; the replay
// *reading* endpoints stay stubs.
func (s *Server) handleRecord(w http.ResponseWriter, r *http.Request) {
	withRecordCORS(w, s.Cfg.CORSMaxAge)

	body, err := io.ReadAll(io.LimitReader(r.Body, maxRecordBytes+1))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if len(body) > maxRecordBytes {
		httpx.PayloadTooLarge(w, httpx.ErrorBody{"reason": "payload_too_large", "maxBytes": maxRecordBytes, "size": len(body)})
		return
	}

	// The reference validates with a discriminated union of 'record' | 'heatmap'
	// and reports the treeified zod error; a bad `type` is a 400 either way.
	var req struct {
		Type    string `json:"type"`
		Payload struct {
			Website   string            `json:"website"`
			Events    []json.RawMessage `json:"events"`
			Timestamp *int64            `json:"timestamp"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		httpx.BadRequest(w, nil)
		return
	}
	if req.Type != "record" && req.Type != "heatmap" {
		httpx.BadRequest(w, httpx.ErrorBody{
			"errors": []string{},
			"properties": ingest.ErrTree{
				Properties: map[string]*ingest.ErrTree{
					"type": {Errors: []string{
						"Invalid discriminator value. Expected 'record' | 'heatmap'"}},
				},
			},
		})
		return
	}
	if len(req.Payload.Events) == 0 {
		httpx.WriteJSON(w, 200, map[string]any{"ok": true})
		return
	}
	_ = req.Payload.Website

	cacheHeader := r.Header.Get("x-umami-cache")
	if cacheHeader == "" {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "Missing session token."})
		return
	}
	claims, ok := s.Auth.Secret.ParseJWT(cacheHeader)
	if !ok {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "Invalid session token."})
		return
	}
	tokenType, _ := claims["type"].(string)
	websiteID, _ := claims["websiteId"].(string)
	sessionID, _ := claims["sessionId"].(string)
	visitID, _ := claims["visitId"].(string)
	if tokenType != "cache" || sessionID == "" || visitID == "" || websiteID != req.Payload.Website {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "Invalid session token."})
		return
	}

	website, err := s.Store.GetWebsite(r.Context(), websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if website == nil {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "Website not found."})
		return
	}
	cfg := parseRecorderConfig(website.ReplayConfig)
	replayEnabled := cfg.ReplayEnabled != nil && *cfg.ReplayEnabled
	heatmapEnabled := cfg.HeatmapEnabled != nil && *cfg.HeatmapEnabled
	if !website.RecorderEnabled {
		httpx.WriteJSON(w, 200, map[string]any{"ok": false, "reason": "recorder_disabled"})
		return
	}

	// Bot gate, exactly as in src/app/api/record/route.ts: a bot gets the same
	// `{beep:"boop"}` answer /api/send uses, after the recorder checks and before
	// any write.
	if s.collector.BotBlocked(r) {
		httpx.WriteJSON(w, 200, map[string]any{"beep": "boop"})
		return
	}
	if s.collector.IPBlocked(r) {
		httpx.Forbidden(w, nil)
		return
	}

	switch req.Type {
	case "record":
		if !replayEnabled {
			httpx.WriteJSON(w, 200, map[string]any{"ok": false, "reason": "replay_disabled"})
			return
		}
		fallbackMs := time.Now().Unix() * 1000
		if req.Payload.Timestamp != nil {
			fallbackMs = *req.Payload.Timestamp * 1000
		}
		minTS, maxTS := int64(0), int64(0)
		count := 0
		for _, raw := range req.Payload.Events {
			count++
			var e struct {
				Timestamp *int64 `json:"timestamp"`
			}
			if json.Unmarshal(raw, &e) == nil && e.Timestamp != nil && *e.Timestamp > 0 {
				if minTS == 0 || *e.Timestamp < minTS {
					minTS = *e.Timestamp
				}
				if *e.Timestamp > maxTS {
					maxTS = *e.Timestamp
				}
			}
		}
		if minTS == 0 {
			minTS = fallbackMs
		}
		if maxTS == 0 {
			maxTS = fallbackMs
		}
		chunkIndex := time.Now().Unix()
		if req.Payload.Timestamp != nil {
			chunkIndex = *req.Payload.Timestamp
		}
		eventsJSON, _ := json.Marshal(req.Payload.Events)
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write(eventsJSON)
		_ = zw.Close()
		if err := s.Store.CreateReplay(r.Context(), queries.ReplayRow{
			WebsiteID: websiteID, SessionID: sessionID, VisitID: visitID,
			ChunkIndex: int(chunkIndex), Events: buf.Bytes(), EventCount: count,
			StartedAt: time.UnixMilli(minTS), EndedAt: time.UnixMilli(maxTS),
		}); err != nil {
			log.Printf("record replay: %v", err)
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"ok": true})
		return
	case "heatmap":
		if !heatmapEnabled {
			httpx.WriteJSON(w, 200, map[string]any{"ok": false, "reason": "heatmap_disabled"})
			return
		}
		fallbackMs := time.Now().Unix() * 1000
		if req.Payload.Timestamp != nil {
			fallbackMs = *req.Payload.Timestamp * 1000
		}
		for _, raw := range req.Payload.Events {
			var e struct {
				Type      string `json:"type"`
				URL       string `json:"url"`
				X         *int   `json:"x"`
				Y         *int   `json:"y"`
				PageX     *int   `json:"pageX"`
				PageY     *int   `json:"pageY"`
				PageW     *int   `json:"pageW"`
				PageH     *int   `json:"pageH"`
				ViewportW *int   `json:"viewportW"`
				ViewportH *int   `json:"viewportH"`
				ScrollPct *int   `json:"scrollPct"`
				Timestamp *int64 `json:"timestamp"`
			}
			if err := json.Unmarshal(raw, &e); err != nil {
				continue
			}
			eventType := 2
			if e.Type == "click" {
				eventType = 1
			}
			ts := time.UnixMilli(fallbackMs)
			if e.Timestamp != nil {
				ts = time.UnixMilli(*e.Timestamp)
			}
			row := queries.HeatmapRow{
				WebsiteID: websiteID, SessionID: sessionID, VisitID: visitID,
				URLPath: urlPathOf(e.URL), EventType: eventType, PageW: e.PageW, PageH: e.PageH,
				ViewportW: e.ViewportW, ViewportH: e.ViewportH, CreatedAt: ts,
			}
			if eventType == 1 {
				row.X, row.Y, row.PageX, row.PageY = e.X, e.Y, e.PageX, e.PageY
			} else {
				row.ScrollPct = e.ScrollPct
			}
			if err := s.Store.CreateHeatmapEvent(r.Context(), row); err != nil {
				log.Printf("record heatmap: %v", err)
			}
		}
		httpx.WriteJSON(w, 200, map[string]any{"ok": true})
		return
	}
	httpx.BadRequest(w, nil)
}

// withRecordCORS applies the narrow CORS policy /api/record uses (src/lib/cors.ts).
func withRecordCORS(w http.ResponseWriter, corsMaxAge string) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Headers", "Content-Type, x-umami-cache")
	h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	h.Set("Access-Control-Max-Age", corsMaxAge)
}

func urlPathOf(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := urlParse(raw)
	if err != nil || u == nil {
		return raw
	}
	return u.Path
}

// handleReplayDetail ports GET /api/websites/{id}/replays/{replayId}: the chunk
// list for one visit, with the `until`/`chunkIndex`/`eventIndex` truncation and
// the rrweb fragment reassembly the reference performs before replying.
func (s *Server) handleReplayDetail(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	visitID := chi.URLParam(r, "replayId")
	allowed, err := s.checker().CanViewAuthenticatedWebsite(ctxOf(r), rc.Auth, websiteID)
	if err != nil || !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	if visitID != "" && !isZodUUIDString(visitID) {
		writeEmptyServerError(w)
		return
	}

	query := r.URL.Query()
	until := parseOptionalInteger(query.Get("until"))
	endChunkIndex := parseOptionalInteger(query.Get("chunkIndex"))
	endEventIndex := parseOptionalInteger(query.Get("eventIndex"))
	opt := queries.ReplayChunkOptions{ChunkIdx: endChunkIndex}
	if until != nil {
		t := time.UnixMilli(*until)
		opt.Until = &t
	}
	chunks, err := s.Store.GetReplayChunks(ctxOf(r), websiteID, visitID, opt)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}

	merged := mergeReplayEvents(chunks, until, endChunkIndex, endEventIndex)
	events := queries.RestoreReplayFragments(merged)
	var sessionID, startedAt, endedAt any
	if len(chunks) > 0 {
		sessionID = chunks[0].SessionID
		startedAt = chunks[0].StartedAt
		endedAt = chunks[len(chunks)-1].EndedAt
	}
	httpx.WriteJSON(w, 200, map[string]any{
		"sessionId": sessionID, "events": events, "startedAt": startedAt,
		"endedAt": endedAt, "eventCount": len(events), "chunkCount": len(chunks),
	})
}

// parseOptionalInteger mirrors the route's parseOptionalInteger: empty or
// non-integer values are undefined, not errors.
func parseOptionalInteger(raw string) *int64 {
	if raw == "" {
		return nil
	}
	n, bad := replayJSInteger(raw)
	if bad != "" {
		return nil
	}
	return &n
}

// mergeReplayEvents ports mergeReplayEvents: apply chunkIndex as an inclusive
// upper bound on chunk.chunkIndex, then truncate by until/eventIndex, and sort
// by timestamp only when the surviving sequence went backwards.
func mergeReplayEvents(chunks []queries.ReplayChunk, until *int64, endChunkIndex, endEventIndex *int64) []any {
	events := []any{}
	isSorted := true
	lastTimestamp := int64(-1 << 62)
	for _, chunk := range chunks {
		if endChunkIndex != nil && int64(chunk.ChunkIndex) > *endChunkIndex {
			continue
		}
		for idx, event := range chunk.Events {
			timestamp, hasTS := replayEventTimestamp(event)
			if endChunkIndex != nil && int64(chunk.ChunkIndex) == *endChunkIndex &&
				endEventIndex != nil && int64(idx) > *endEventIndex {
				continue
			}
			if until != nil && hasTS && timestamp > *until {
				continue
			}
			if hasTS {
				if timestamp < lastTimestamp {
					isSorted = false
				} else {
					lastTimestamp = timestamp
				}
			}
			events = append(events, event)
		}
	}
	if !isSorted {
		sort.SliceStable(events, func(i, j int) bool {
			ti, _ := replayEventTimestamp(events[i])
			tj, _ := replayEventTimestamp(events[j])
			return ti < tj
		})
	}
	return events
}

func replayEventTimestamp(event any) (int64, bool) {
	m, ok := event.(map[string]any)
	if !ok {
		return 0, false
	}
	raw, ok := m["timestamp"]
	if !ok {
		return 0, false
	}
	n, bad := replayJSIntegerValue(raw)
	if bad != "" {
		return 0, false
	}
	return n, true
}

// replayJSInteger mirrors Number(raw) + Number.isInteger for a query value.
func replayJSInteger(raw string) (int64, string) {
	f, bad := jsNumber(raw)
	if bad != "" {
		return 0, bad
	}
	if f != math.Trunc(f) {
		return 0, "not-integer"
	}
	return int64(f), ""
}

func replayJSIntegerValue(raw any) (int64, string) {
	switch v := raw.(type) {
	case float64:
		if v != math.Trunc(v) || math.IsInf(v, 0) || math.IsNaN(v) {
			return 0, "not-integer"
		}
		return int64(v), ""
	case string:
		return replayJSInteger(v)
	}
	return 0, "not-number"
}
