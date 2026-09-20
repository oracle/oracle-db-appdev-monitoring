// Copyright (c) 2025, 2026, Oracle and/or its affiliates.

package collector

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"sync"
	"time"

	"github.com/oracle/oracle-db-appdev-monitoring/v2/config"
	"github.com/oracle/oracle-db-appdev-monitoring/v2/db"
	"github.com/prometheus/client_golang/prometheus"
)

// Exporter collects Oracle DB metrics. It implements prometheus.Collector.
type Exporter struct {
	*config.MetricsConfiguration
	ctx context.Context
	// mu serializes scrapes. Collect must not take it in scheduled mode, as a scrape may hold it
	// for as long as its slowest query.
	mu *sync.Mutex
	// resultsMu guards scrapeResults, the last completed scheduled scrape snapshot.
	resultsMu           sync.RWMutex
	metricsToScrape     map[string]*config.Metric
	customMetricsHashes [][sha256.Size]byte
	duration, error     prometheus.Gauge
	databaseDuration    *prometheus.GaugeVec
	// metricScrapeDuration tracks how long the last scrape of each individual metric took, per database.
	// It is nil unless metrics.perMetricScrapeDuration.enabled is set; a nil vector disables the metric.
	metricScrapeDuration *prometheus.GaugeVec
	totalScrapes         prometheus.Counter
	scrapeErrors         *prometheus.CounterVec
	scrapeResults        []prometheus.Metric
	scrapeRequests       chan struct{}
	databases            []*db.Database
	metricsCaches        map[*db.Database]*MetricsCache
	logger               *slog.Logger
	allConstLabels       []string
}

type MetricsCache struct {
	// The outer map is to be initialized at startup, and when metrics are reloaded.
	// Read access is concurrent, write access is (and must) be from a single thread.
	cache map[*config.Metric]*MetricCacheRecord
}

// MetricCacheRecord stores metadata associated with a given Metric
// As one metric may have multiple prometheus.Metric representations,
// These are cached as a map value.
type MetricCacheRecord struct {
	// PrometheusMetrics stores cached prometheus metric values.
	// Used when custom scrape intervals are used, and the metric must be returned to the collector, but not scraped.
	PrometheusMetrics []prometheus.Metric
	// LastScraped is the collector tick time when the metric was last computed.
	LastScraped *time.Time
}
