package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	upBytesDesc = prometheus.NewDesc(
		"name_traffic_upload_bytes_total", "Total bytes uploaded by each name.",
		[]string{"name", "enable"}, nil,
	)
	downBytesDesc = prometheus.NewDesc(
		"name_traffic_download_bytes_total", "Total bytes downloaded by each name.",
		[]string{"name", "enable"}, nil,
	)
	quotaDesc = prometheus.NewDesc(
		"sui_client_quota_bytes", "Client traffic limit in bytes, zero if unlimited.",
		[]string{"name"}, nil,
	)
	expiryDesc = prometheus.NewDesc(
		"sui_client_expiry_timestamp_seconds", "Client expiry as Unix seconds, zero if unset.",
		[]string{"name"}, nil,
	)
	successDesc = prometheus.NewDesc(
		"sui_scrape_success", "Whether all S-UI client metrics were read successfully.", nil, nil,
	)
	lastSuccessDesc = prometheus.NewDesc(
		"sui_last_success_timestamp_seconds", "Unix seconds of the latest successful client scrape since startup, or zero.", nil, nil,
	)
)

type EmailTrafficCollector struct {
	db          *sql.DB
	lastSuccess atomic.Int64
}

func (c *EmailTrafficCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- upBytesDesc
	ch <- downBytesDesc
	ch <- quotaDesc
	ch <- expiryDesc
	ch <- successDesc
	ch <- lastSuccessDesc
}

type clientTraffic struct {
	name          string
	enabled       bool
	up, down      int64
	quota, expiry sql.NullInt64
}

func (c *EmailTrafficCollector) clients(ctx context.Context) ([]clientTraffic, error) {
	// Legacy schemas lack one or both optional columns. Never fetch sensitive
	// configuration fields or fabricate an unlimited plan for a missing column.
	var hasVolume, hasExpiry bool
	err := c.db.QueryRowContext(ctx, `SELECT
        EXISTS(SELECT 1 FROM pragma_table_info('clients') WHERE name = 'volume'),
        EXISTS(SELECT 1 FROM pragma_table_info('clients') WHERE name = 'expiry')`).Scan(&hasVolume, &hasExpiry)
	if err != nil {
		return nil, err
	}
	volume, expiry := "NULL", "NULL"
	if hasVolume {
		volume = "volume"
	}
	if hasExpiry {
		expiry = "expiry"
	}
	rows, err := c.db.QueryContext(ctx, "SELECT name, up, down, enable, "+volume+", "+expiry+" FROM clients")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []clientTraffic
	seen := make(map[string]bool)
	for rows.Next() {
		var t clientTraffic
		if err := rows.Scan(&t.name, &t.up, &t.down, &t.enabled, &t.quota, &t.expiry); err != nil {
			return nil, err
		}
		if seen[t.name] {
			return nil, errors.New("duplicate S-UI client name")
		}
		seen[t.name] = true
		result = append(result, t)
	}
	return result, rows.Err()
}

func (c *EmailTrafficCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	clients, err := c.clients(ctx)
	success := 0.0
	if err != nil {
		log.Printf("Error reading S-UI clients: %v", err)
	} else {
		success = 1
		c.lastSuccess.Store(time.Now().Unix())
		for _, t := range clients {
			enabled := strconv.FormatBool(t.enabled)
			ch <- prometheus.MustNewConstMetric(upBytesDesc, prometheus.CounterValue, float64(t.up), t.name, enabled)
			ch <- prometheus.MustNewConstMetric(downBytesDesc, prometheus.CounterValue, float64(t.down), t.name, enabled)
			if t.quota.Valid {
				ch <- prometheus.MustNewConstMetric(quotaDesc, prometheus.GaugeValue, float64(max(0, t.quota.Int64)), t.name)
			}
			if t.expiry.Valid {
				ch <- prometheus.MustNewConstMetric(expiryDesc, prometheus.GaugeValue, float64(max(0, t.expiry.Int64)), t.name)
			}
		}
	}
	ch <- prometheus.MustNewConstMetric(successDesc, prometheus.GaugeValue, success)
	ch <- prometheus.MustNewConstMetric(lastSuccessDesc, prometheus.GaugeValue, float64(c.lastSuccess.Load()))
}
