package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	maxTimestamps = 1440
	maxPoints     = 8192
)

type trafficHandler struct {
	db *sql.DB
}

type trafficPoint struct {
	TS       int64  `json:"ts"`
	Resource string `json:"resource"`
	Tag      string `json:"tag"`
	Type     string `json:"type"`
	Up       int64  `json:"up"`
	Down     int64  `json:"down"`
}

type trafficPage struct {
	Points    []trafficPoint `json:"points"`
	NextSince int64          `json:"nextSince"`
}

var errBucketTooLarge = errors.New("too many series in one S-UI timestamp")

func (h trafficHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["since"]) > 1 || len(q["limit"]) > 1 {
		http.Error(w, "invalid query", http.StatusBadRequest)
		return
	}
	since := int64(0)
	if q.Has("since") {
		since, err = strconv.ParseInt(q.Get("since"), 10, 64)
		if err != nil || since < 0 {
			http.Error(w, "since must be Unix seconds", http.StatusBadRequest)
			return
		}
	}
	limit := 120
	if q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil || limit < 1 || limit > maxTimestamps {
			http.Error(w, "limit must be between 1 and 1440", http.StatusBadRequest)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := h.page(ctx, since, limit)
	if errors.Is(err, errBucketTooLarge) {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	if err != nil {
		log.Printf("Error reading S-UI history: %v", err)
		http.Error(w, "S-UI traffic history unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(page); err != nil {
		log.Printf("Error sending S-UI history: %v", err)
	}
}

func (h trafficHandler) page(ctx context.Context, since int64, limit int) (trafficPage, error) {
	page := trafficPage{Points: []trafficPoint{}}
	// Deleted tags and older databases without metadata retain their bytes.
	var hasIn, hasOut bool
	err := h.db.QueryRowContext(ctx, `SELECT
        (SELECT count(*) FROM pragma_table_info('inbounds') WHERE name IN ('tag','type')) = 2,
        (SELECT count(*) FROM pragma_table_info('outbounds') WHERE name IN ('tag','type')) = 2`).Scan(&hasIn, &hasOut)
	if err != nil {
		return page, err
	}
	inType, outType := "NULL", "NULL"
	if hasIn {
		inType = "(SELECT type FROM inbounds WHERE tag = s.tag LIMIT 1)"
	}
	if hasOut {
		outType = "(SELECT type FROM outbounds WHERE tag = s.tag LIMIT 1)"
	}

	// S-UI writes both directions to the same bucket over many commits.
	// Select all series for each timestamp in one SQLite snapshot. Fetch one
	// extra timestamp to distinguish end of history from a full page.
	// Unary + rules out SQLite's resource-first index for these predicates.
	// Otherwise a one-minute refresh can scan a whole month of traffic twice.
	rows, err := h.db.QueryContext(ctx, `
        WITH stamps AS (
            SELECT DISTINCT date_time FROM stats
            WHERE date_time >= ? AND +resource IN ('inbound','outbound')
            ORDER BY date_time LIMIT ?
        )
        SELECT s.date_time, s.resource, s.tag,
               coalesce(CASE WHEN s.resource='inbound' THEN `+inType+` ELSE `+outType+` END, ''),
               sum(CASE WHEN s.direction=1 THEN s.traffic ELSE 0 END),
               sum(CASE WHEN s.direction=0 THEN s.traffic ELSE 0 END)
        FROM stats s
        WHERE s.date_time IN (SELECT date_time FROM stamps) AND +s.resource IN ('inbound','outbound')
        GROUP BY s.date_time, s.resource, s.tag
        ORDER BY s.date_time, s.resource, s.tag
        LIMIT ?`, since, limit+1, maxPoints+1)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	stamps, start := 0, 0
	for rows.Next() {
		var point trafficPoint
		if err := rows.Scan(&point.TS, &point.Resource, &point.Tag, &point.Type, &point.Up, &point.Down); err != nil {
			return page, err
		}
		if len(page.Points) == 0 || point.TS != page.Points[start].TS {
			stamps++
			start = len(page.Points)
		}
		if stamps > limit || len(page.Points) >= maxPoints {
			if start == 0 {
				return page, errBucketTooLarge
			}
			page.Points = page.Points[:start]
			page.NextSince = point.TS
			break
		}
		page.Points = append(page.Points, point)
	}
	return page, rows.Err()
}
