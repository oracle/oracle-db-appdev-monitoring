// Copyright (c) 2021, 2026, Oracle and/or its affiliates.
// Licensed under the Universal Permissive License v 1.0 as shown at https://oss.oracle.com/licenses/upl.
// Portions Copyright (c) 2016 Seth Miller <seth@sethmiller.me>

package collector

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oracle/oracle-db-appdev-monitoring/v3/config"
	"github.com/oracle/oracle-db-appdev-monitoring/v3/db"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"google.golang.org/protobuf/proto"
)

var (
	namespace    = "oracledb"
	exporterName = "exporter"
)

// Values of the "result" label on oracledb_exporter_last_metric_scrape_duration_seconds.
const (
	scrapeResultSuccess = "success"
	scrapeResultError   = "error"
)

// ScrapeResult is container structure for error handling
type ScrapeResult struct {
	Err         error
	Metric      config.Metric
	ScrapeStart time.Time
}

// newMetricScrapeDurationVec builds the per-metric scrape duration vector, or returns nil when the
// feature is disabled. A nil vector disables the metric entirely: nothing is recorded, and nothing is
// reported. The metric is opt-in because it adds one series per metric definition and database, which
// is significant for deployments monitoring many databases.
func newMetricScrapeDurationVec(m *config.MetricsConfiguration) *prometheus.GaugeVec {
	if !m.PerMetricScrapeDurationEnabled() {
		return nil
	}
	return prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: namespace,
		Subsystem: exporterName,
		Name:      "last_metric_scrape_duration_seconds",
		Help:      "Duration of the last scrape of an individual metric from Oracle DB, in seconds.",
	}, []string{"collector", "metric", m.DatabaseLabel(), "result"})
}

// NewExporter creates a new Exporter instance
func NewExporter(logger *slog.Logger, m *config.MetricsConfiguration, databases []*db.Database) *Exporter {
	return NewExporterContext(context.Background(), logger, m, databases)
}

// NewExporterContext creates an exporter whose on-demand scrapes stop when ctx is canceled.
func NewExporterContext(ctx context.Context, logger *slog.Logger, m *config.MetricsConfiguration, databases []*db.Database) *Exporter {
	var allConstLabels []string
	// All the metrics of the same name need to have the same set of labels
	// If a label is set for a particular database, it must be included also
	// in the same metrics collected from other databases. It will just be
	// set to a blank value.
	for _, database := range databases {
		for label := range database.Config.Labels {
			if !slices.Contains(allConstLabels, label) {
				allConstLabels = append(allConstLabels, label)
			}
		}
	}
	e := &Exporter{
		ctx:            ctx,
		mu:             &sync.Mutex{},
		scrapeRequests: make(chan struct{}, 1),
		duration: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: exporterName,
			Name:      "last_scrape_duration_seconds",
			Help:      "Duration of the last scrape of metrics from Oracle DB.",
		}),
		databaseDuration: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: exporterName,
			Name:      "last_database_scrape_duration_seconds",
			Help:      "Duration of the last scrape of metrics from an Oracle DB.",
		}, []string{m.DatabaseLabel()}),
		metricScrapeDuration: newMetricScrapeDurationVec(m),
		totalScrapes: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: exporterName,
			Name:      "scrapes_total",
			Help:      "Total number of times Oracle DB was scraped for metrics.",
		}),
		scrapeErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: exporterName,
			Name:      "scrape_errors_total",
			Help:      "Total scrape errors from a Oracle AI Database instance.",
		}, []string{"collector", m.DatabaseLabel()}),
		error: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: exporterName,
			Name:      "last_scrape_error",
			Help:      "Whether the last scrape of metrics from Oracle DB resulted in an error (1 for error, 0 for success).",
		}),
		logger:               logger,
		MetricsConfiguration: m,
		databases:            databases,
		allConstLabels:       allConstLabels,
	}
	metricsToScrape, hashes, err := config.LoadMetricsWithFingerprints(logger, m)
	if err != nil {
		logger.Error("failed to load custom metrics during startup; continuing with default metrics only", "error", err)
		metricsToScrape = config.DefaultMetrics(logger, m.Metrics)
	}
	e.metricsToScrape = metricsToScrape
	e.customMetricsHashes = hashes
	e.initCache()
	return e
}

func (e *Exporter) InitializeDatabases() {
	e.InitializeDatabasesContext(context.Background())
}

// InitializeDatabasesContext stops starting new warmups when shutdown begins.
func (e *Exporter) InitializeDatabasesContext(ctx context.Context) {
	for _, database := range e.databases {
		if ctx.Err() != nil {
			return
		}
		e.logger.Info("Starting database connection warmup", "database", database.Name)
		if err := database.WarmupConnectionPool(e.logger, e.MetricsConfiguration.ConnectionBackoff()); err != nil {
			e.logger.Error("Database startup warmup failed", "error", err, "database", database.Name)
		}
		e.requestScheduledScrape()
	}
}

func (e *Exporter) constLabels() map[string]string {
	// All the metrics of the same name need to have the same labels
	// If a label is set for a particular database, it must be included also
	// in the same metrics collected from other databases. It will just be
	// set to a blank value.
	labels := map[string]string{}
	for _, label := range e.allConstLabels {
		labels[label] = ""
	}
	return labels
}

// Describe describes all the metrics exported by the Oracle DB exporter.
func (e *Exporter) Describe(ch chan<- *prometheus.Desc) {
	// We cannot know in advance what metrics the exporter will generate
	// So we use the poor man's describe method: Run a collect
	// and send the descriptors of all the collected metrics. The problem
	// here is that we need to connect to the Oracle DB. If it is currently
	// unavailable, the descriptors will be incomplete. Since this is a
	// stand-alone exporter and not used as a library within other code
	// implementing additional metrics, the worst that can happen is that we
	// don't detect inconsistent metrics created by this exporter
	// itself. Also, a change in the monitored Oracle instance may change the
	// exported metrics during the runtime of the exporter.

	metricCh := make(chan prometheus.Metric)
	doneCh := make(chan struct{})

	go func() {
		for m := range metricCh {
			ch <- m.Desc()
		}
		close(doneCh)
	}()

	e.Collect(metricCh)
	close(metricCh)
	<-doneCh
}

// Collect implements prometheus.Collector.
func (e *Exporter) Collect(ch chan<- prometheus.Metric) {
	// they are running scheduled scrapes we should only scrape new data
	// on the interval
	if e.scrapeInterval() != 0 {
		// Serve the last completed snapshot without waiting for a scrape in progress.
		for _, r := range e.latestScrapeResults() {
			ch <- r
		}
		return
	}

	// otherwise do a normal scrape per request
	e.mu.Lock() // ensure no simultaneous scrapes
	defer e.mu.Unlock()
	if e.ctx.Err() != nil {
		return
	}
	now := time.Now()
	e.scrape(e.ctx, ch, &now)
	e.collectScrapeMetadata(ch)
}

func (e *Exporter) collectScrapeMetadata(ch chan<- prometheus.Metric) {
	ch <- e.duration
	e.databaseDuration.Collect(ch)
	if e.metricScrapeDuration != nil {
		e.metricScrapeDuration.Collect(ch)
	}
	ch <- e.totalScrapes
	ch <- e.error
	e.scrapeErrors.Collect(ch)
	for _, db := range e.databases {
		ch <- e.databaseUpMetric(db)
	}
}

// RunScheduledScrapes is only relevant for users of this package that want to set the scrape on a timer
// rather than letting it be per Collect call
func (e *Exporter) RunScheduledScrapes(ctx context.Context) {
	interval := e.scrapeInterval()
	if interval == 0 || ctx.Err() != nil {
		return
	}

	e.doScrape(ctx, time.Now())

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case tick := <-ticker.C:
			e.doScrape(ctx, tick)
		case <-e.scrapeRequests:
			e.doScrape(ctx, time.Now())
		case <-ctx.Done():
			return
		}
	}
}

func (e *Exporter) requestScheduledScrape() {
	if e.scrapeInterval() == 0 || e.scrapeRequests == nil {
		return
	}

	// Do not let database warmup block on the scheduler. If a scrape is already queued,
	// the next scheduled scrape will pick up all databases that are ready by then.
	select {
	case e.scrapeRequests <- struct{}{}:
	default:
	}
}

func (e *Exporter) scrapeInterval() time.Duration {
	if e.MetricsConfiguration == nil || e.MetricsConfiguration.Metrics.ScrapeInterval == nil {
		return 0
	}
	return e.ScrapeInterval()
}

func (e *Exporter) doScrape(ctx context.Context, tick time.Time) {
	e.mu.Lock() // ensure no simultaneous scrapes
	defer e.mu.Unlock()
	if ctx.Err() == nil {
		e.scheduledScrape(ctx, &tick)
	}
}

func (e *Exporter) scheduledScrape(ctx context.Context, tick *time.Time) {
	metricCh := make(chan prometheus.Metric, 5)
	metadataCh := make(chan prometheus.Metric, 5)

	results := []prometheus.Metric{}
	var wg sync.WaitGroup
	wg.Go(func() {
		for metric := range metricCh {
			results = append(results, metric)
		}
		for metric := range metadataCh {
			results = append(results, freezeMetric(metric))
		}
	})
	e.scrape(ctx, metricCh, tick)
	close(metricCh)
	e.collectScrapeMetadata(metadataCh)
	close(metadataCh)
	wg.Wait()
	// Publish the complete snapshot at once, so Collect never sees a partial scrape.
	if ctx.Err() == nil {
		e.setScrapeResults(results)
	}
}

// frozenMetric holds the value of a mutable metadata metric at scrape completion.
type frozenMetric struct {
	desc   *prometheus.Desc
	sample *dto.Metric
}

func freezeMetric(metric prometheus.Metric) prometheus.Metric {
	sample := &dto.Metric{}
	if err := metric.Write(sample); err != nil {
		return prometheus.NewInvalidMetric(metric.Desc(), err)
	}
	return frozenMetric{desc: metric.Desc(), sample: sample}
}

func (m frozenMetric) Desc() *prometheus.Desc { return m.desc }

func (m frozenMetric) Write(out *dto.Metric) error {
	proto.Reset(out)
	proto.Merge(out, m.sample)
	return nil
}

// latestScrapeResults returns the last completed scheduled scrape snapshot. A published
// snapshot is never modified, so callers may read it after the lock is released.
func (e *Exporter) latestScrapeResults() []prometheus.Metric {
	e.resultsMu.RLock()
	defer e.resultsMu.RUnlock()
	return e.scrapeResults
}

func (e *Exporter) setScrapeResults(results []prometheus.Metric) {
	e.resultsMu.Lock()
	defer e.resultsMu.Unlock()
	e.scrapeResults = results
}

func (e *Exporter) scrapeDatabase(ctx context.Context, ch chan<- prometheus.Metric, errChan chan<- error, d *db.Database, tick *time.Time) {
	// collect total scrape time per database
	dbScrapeStart := time.Now()
	wg := &sync.WaitGroup{}
	defer func() {
		wg.Wait()
		e.databaseDuration.WithLabelValues(d.Name).Set(time.Since(dbScrapeStart).Seconds())
	}()

	// If the database configuration is invalid, do not attempt to ping or reestablish the database connection.
	if retryAfter := d.IsValid(); retryAfter != nil {
		e.logger.Warn("Invalid database configuration", "database", d.Name, "retry_after", retryAfter)
		errChan <- fmt.Errorf("database %s is invalid, will not be scraped", d.Name)
		return
	}
	if !d.StartupReady() {
		e.logger.Info("Database connection in progress", "database", d.Name)
		errChan <- nil
		return
	}
	// If ping fails, we will try again on the next iteration of metrics scraping
	if err := d.Ping(e.logger, e.MetricsConfiguration.ConnectionBackoff()); err != nil {
		e.logger.Error("Error pinging database", "error", err, "database", d.Name)
		errChan <- err
		return
	}
	e.logger.Debug("Successfully pinged Oracle AI Database: "+db.MaskDSN(d.Config.URL), "database", d.Name)

	cache := e.metricsCache(d)
	generation := e.currentCacheGeneration()
	metricsToScrape := 0
	for _, metric := range e.metricsToScrape {
		metric := metric //https://golang.org/doc/faq#closures_and_goroutines
		isScrapeMetric := e.isScrapeMetric(e.logger, tick, metric, d)
		metricsToScrape++
		wg.Add(1)
		go func() {
			defer wg.Done()
			// If the metric doesn't need to be scraped, send the cached values
			if !isScrapeMetric {
				cache.SendAll(ch, metric)
				errChan <- nil
				return
			}
			// Serve the cached values of a metric with a custom scrape interval while it refreshes in
			// the background, so a slow query does not hold up the scrape.
			if e.refreshesInBackground(metric) {
				e.startBackgroundRefresh(d, cache, generation, metric, tick)
				cache.SendAll(ch, metric)
				errChan <- cache.LastRefreshError(metric)
				return
			}
			scrapeError := e.scrapeAndRecordMetric(ctx, d, cache, generation, ch, metric)
			errChan <- scrapeError
			if scrapeError == nil {
				cache.SetLastScraped(metric, tick)
			}
		}()
	}
}

// scrapeAndRecordMetric scrapes a single metric and records its duration and errors. The results are
// sent to ch, unless it is nil, and replace the cached values of the metric.
func (e *Exporter) scrapeAndRecordMetric(ctx context.Context, d *db.Database, cache *MetricsCache, generation uint64, ch chan<- prometheus.Metric, metric *config.Metric) error {
	e.logger.Debug("About to scrape metric",
		"Context", metric.Context,
		"MetricsDesc", fmt.Sprint(metric.MetricsDesc),
		"MetricsType", fmt.Sprint(metric.MetricsType),
		"MetricsBuckets", fmt.Sprint(metric.MetricsBuckets), // ignored unless histogram
		"Labels", fmt.Sprint(metric.Labels),
		"FieldToAppend", metric.FieldToAppend,
		"IgnoreZeroResult", metric.IgnoreZeroResult,
		"Request", metric.Request,
		"database", d.Name)

	if err := e.validateMetric(d, metric); err != nil {
		return err
	}

	scrapeStart := time.Now()
	scrapeError := e.scrapeMetric(ctx, d, cache, ch, metric)
	elapsed := time.Since(scrapeStart)
	if scrapeError != nil {
		e.observeCurrentMetricScrapeDuration(generation, d, metric, scrapeResultError, elapsed)
		if shouldLogScrapeError(scrapeError, metric.IgnoreZeroResult) {
			e.logger.Error("Error scraping metric",
				"Context", metric.Context,
				"MetricsDesc", fmt.Sprint(metric.MetricsDesc),
				"duration", elapsed,
				"error", scrapeError,
				"database", d.Name)
		}
		if counter, err := e.scrapeErrors.GetMetricWithLabelValues(metric.Context, d.Name); err == nil {
			counter.Inc()
		} else {
			e.logger.Debug("Unable to record metric scrape error", "metric", metric.ID, "database", d.Name, "error", err)
		}
		return scrapeError
	}
	e.observeCurrentMetricScrapeDuration(generation, d, metric, scrapeResultSuccess, elapsed)
	e.logger.Debug("Successfully scraped metric",
		"Context", metric.Context,
		"MetricDesc", fmt.Sprint(metric.MetricsDesc),
		"duration", elapsed,
		"database", d.Name)
	return nil
}

// validateMetric checks that a metric definition can be scraped.
func (e *Exporter) validateMetric(d *db.Database, metric *config.Metric) error {
	if len(metric.Request) == 0 {
		e.logger.Error("Error scraping for "+fmt.Sprint(metric.MetricsDesc)+". Did you forget to define request in your toml file?", "database", d.Name)
		return errors.New("scrape request not found")
	}

	if len(metric.MetricsDesc) == 0 {
		e.logger.Error("Error scraping for query"+fmt.Sprint(metric.Request)+". Did you forget to define metricsdesc in your toml file?", "database", d.Name)
		return errors.New("metricsdesc not found")
	}

	for column, metricType := range metric.MetricsType {
		if metricType == "histogram" {
			if _, ok := metric.MetricsBuckets[column]; !ok {
				e.logger.Error("Unable to find MetricsBuckets configuration key for metric. (metric="+column+")", "database", d.Name)
				return errors.New("metricsbuckets not found")
			}
		}
	}
	return nil
}

func (e *Exporter) scrape(ctx context.Context, ch chan<- prometheus.Metric, tick *time.Time) {
	e.totalScrapes.Inc()
	errChan := make(chan error, len(e.metricsToScrape)*len(e.databases))
	begun := time.Now()
	if e.checkIfMetricsChanged() {
		e.reloadMetrics()
	}

	// Scrape all databases
	var wg sync.WaitGroup
	for _, db := range e.databases {
		db := db
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.scrapeDatabase(ctx, ch, errChan, db, tick)
		}()
	}

	// wait for database scrapes to complete before closing the error channel
	go func() {
		wg.Wait()
		close(errChan)
	}()

	// receive results from scrape tasks
	totalErrors := 0.0
	for scrapeError := range errChan {
		if scrapeError != nil {
			totalErrors++
		}
	}

	e.afterScrape(begun, totalErrors)
}

// observeMetricScrapeDuration records how long the last scrape of a single metric took for a
// database. Only one series exists per metric and database at a time: the series for the opposite
// result is removed, so the reported duration always describes the most recent scrape attempt.
// Metrics that were not scraped (for example, because of a custom scrape interval) keep the value
// recorded by their last actual scrape.
func (e *Exporter) observeMetricScrapeDuration(d *db.Database, m *config.Metric, result string, elapsed time.Duration) {
	// The vector is nil when metrics.perMetricScrapeDuration.enabled is false.
	if e.metricScrapeDuration == nil {
		return
	}
	other := scrapeResultSuccess
	if result == scrapeResultSuccess {
		other = scrapeResultError
	}
	e.metricScrapeDuration.DeleteLabelValues(m.Context, m.ID, d.Name, other)
	duration, err := e.metricScrapeDuration.GetMetricWithLabelValues(m.Context, m.ID, d.Name, result)
	if err != nil {
		e.logger.Debug("Unable to record metric scrape duration", "metric", m.ID, "database", d.Name, "error", err)
		return
	}
	duration.Set(elapsed.Seconds())
}

func (e *Exporter) afterScrape(begun time.Time, totalErrors float64) {
	e.duration.Set(time.Since(begun).Seconds())
	e.error.Set(totalErrors)
}

// GetDBs is used by the log exporter to share the database connection
func (e *Exporter) GetDBs() []*db.Database {
	return e.databases
}

func (e *Exporter) checkIfMetricsChanged() bool {
	for i, path := range e.CustomMetricsFiles() {
		if path == "" {
			continue
		}
		e.logger.Debug("Checking modifications in metrics definition file", "file", path)
		sum, err := hashFile(path)
		if err != nil {
			e.logger.Error("Unable to get file hash; treating metrics file as changed until a reload succeeds", "error", err, "file", path)
			return true
		}
		if i >= len(e.customMetricsHashes) || e.customMetricsHashes[i] != sum {
			e.logger.Info("Reloading changed metrics definition file", "file", path)
			return true
		}
	}
	return false
}

func hashFile(path string) ([sha256.Size]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return [sha256.Size]byte{}, err
	}
	return [sha256.Size]byte(h.Sum(nil)), nil
}

// ScrapeMetric collects one metric using the exporter's lifecycle context.
func (e *Exporter) ScrapeMetric(d *db.Database, ch chan<- prometheus.Metric, m *config.Metric) error {
	return e.scrapeMetric(e.ctx, d, e.metricsCache(d), ch, m)
}

func (e *Exporter) scrapeMetric(ctx context.Context, d *db.Database, cache *MetricsCache, ch chan<- prometheus.Metric, m *config.Metric) error {
	e.logger.Debug("Calling function ScrapeGenericValues()")
	return e.scrapeGenericValues(ctx, d, cache, ch, m)
}

// generic method for retrieving metrics. The results are sent to ch, unless it is nil, and replace the
// cached values of the metric once the query has completed.
func (e *Exporter) scrapeGenericValues(ctx context.Context, d *db.Database, cache *MetricsCache, ch chan<- prometheus.Metric, m *config.Metric) error {
	metricsCount := 0
	var results []prometheus.Metric
	var constructionErr error
	emit := func(metric prometheus.Metric) {
		results = append(results, metric)
		if ch != nil {
			ch <- metric
		}
	}
	constLabels := databaseConstLabels(e.constLabels(), d)
	labels := m.GetLabels()

	if duplicatedLabels(constLabels, labels) {
		e.logger.Warn("metric has duplicated labels, skipping", "metric", m.ID, "labels", labels, "database", d.Name)
		return nil
	}

	e.logger.Debug("Constant labels", "labels", constLabels)
	genericParser := func(row map[string]string) error {
		labelValues := make([]string, len(labels))
		for i, label := range labels {
			labelValues[i] = row[label]
		}
		// Construct Prometheus values to sent back
		for metric, metricHelp := range m.MetricsDesc {
			value, ok := parseFloat(e.logger, metric, metricHelp, row)
			if !ok {
				// Skip invalid metric values
				continue
			}
			e.logger.Debug("Query result",
				"value", value)

			// Build metric desc
			suffix := metricNameSuffix(row, metric, m.FieldToAppend)
			fqname := prometheus.BuildFQName(namespace, m.Context, suffix)

			desc := prometheus.NewDesc(
				fqname,
				metricHelp,
				labels,
				constLabels,
			)
			var sample prometheus.Metric
			var err error
			if m.MetricsType[metric] == "histogram" {
				count, countErr := strconv.ParseUint(strings.TrimSpace(row["count"]), 10, 64)
				if countErr != nil {
					e.logger.Error("Unable to convert count value to int (metric=" + metric +
						",metricHelp=" + metricHelp + ",value=<" + row["count"] + ">)")
					continue
				}
				buckets := make(map[float64]uint64)
				for field, le := range m.MetricsBuckets[metric] {
					lelimit, err := strconv.ParseFloat(strings.TrimSpace(le), 64)
					if err != nil {
						e.logger.Error("Unable to convert bucket limit value to float (metric=" + metric +
							",metricHelp=" + metricHelp + ",bucketlimit=<" + le + ">)")
						continue
					}
					counter, err := strconv.ParseUint(strings.TrimSpace(row[field]), 10, 64)
					if err != nil {
						e.logger.Error("Unable to convert ", field, " value to int (metric="+metric+
							",metricHelp="+metricHelp+",value=<"+row[field]+">)")
						continue
					}
					buckets[lelimit] = counter
				}
				sample, err = prometheus.NewConstHistogram(desc, count, value, buckets, labelValues...)
			} else {
				sample, err = prometheus.NewConstMetric(desc, getMetricType(e.logger, metric, m.MetricsType), value, labelValues...)
			}
			if err != nil {
				if constructionErr == nil {
					constructionErr = fmt.Errorf("build Prometheus metric %q: %w", fqname, err)
				}
				continue
			}
			emit(sample)
			metricsCount++
		}
		return nil
	}
	e.logger.Debug("Calling function GeneratePrometheusMetrics()")
	err := e.generatePrometheusMetrics(ctx, d, genericParser, m.Request, getQueryTimeout(e.logger, m, d))
	// Replace the cached values at once, so concurrent readers never see a partial result.
	cache.Store(m, results)
	e.logger.Debug("ScrapeGenericValues() - metricsCount: " + strconv.Itoa(metricsCount))
	if err != nil {
		return err
	}
	if constructionErr != nil {
		return constructionErr
	}
	if !m.IgnoreZeroResult && metricsCount == 0 {
		// a zero result error is returned for caller error identification.
		// https://github.com/oracle/oracle-db-appdev-monitoring/issues/168
		return newZeroResultError()
	}
	return err
}

// inspired by https://kylewbanks.com/blog/query-result-to-map-in-golang
// Parse SQL result and call parsing function to each row
func (e *Exporter) generatePrometheusMetrics(ctx context.Context, d *db.Database, parse func(row map[string]string) error, query string, queryTimeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, unlock, err := d.QueryContext(ctx, query)

	if err != nil {
		return err
	}
	defer unlock()
	defer rows.Close()
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("Oracle query timed out: %w", ctx.Err())
	}

	cols, err := rows.Columns()
	if err != nil {
		return err
	}

	for rows.Next() {
		// Create a slice of interface{}'s to represent each column,
		// and a second slice to contain pointers to each item in the columns slice.
		columns := make([]interface{}, len(cols))
		columnPointers := make([]interface{}, len(cols))
		for i := range columns {
			columnPointers[i] = &columns[i]
		}

		// Scan the result into the column pointers...
		if err := rows.Scan(columnPointers...); err != nil {
			return err
		}

		// Create our map, and retrieve the value for each column from the pointers slice,
		// storing it in the map with the name of the column as the key.
		m := make(map[string]string)
		for i, colName := range cols {
			val := columnPointers[i].(*interface{})
			m[strings.ToLower(colName)] = fmt.Sprintf("%v", *val)
		}
		// Call function to parse row
		if err := parse(m); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (e *Exporter) initCache() {
	e.generationMu.Lock()
	defer e.generationMu.Unlock()
	e.cacheGeneration++
	e.metricsCaches = make(map[*db.Database]*MetricsCache, len(e.databases))
	for _, d := range e.databases {
		e.metricsCaches[d] = NewMetricsCache(e.metricsToScrape)
	}
}

func (e *Exporter) metricsCache(d *db.Database) *MetricsCache {
	return e.metricsCaches[d]
}

func duplicatedLabels(constLabels map[string]string, labels []string) bool {
	labelSet := map[string]bool{}
	for k := range constLabels {
		labelSet[k] = true
	}

	for _, label := range labels {
		if labelSet[label] {
			return true
		}
	}

	return false
}

func getMetricType(logger *slog.Logger, metricType string, metricsType map[string]string) prometheus.ValueType {
	var strToPromType = map[string]prometheus.ValueType{
		"gauge":     prometheus.GaugeValue,
		"counter":   prometheus.CounterValue,
		"histogram": prometheus.UntypedValue,
	}

	strType, ok := metricsType[strings.ToLower(metricType)]
	if !ok {
		return prometheus.GaugeValue
	}
	valueType, ok := strToPromType[strings.ToLower(strType)]
	if !ok {
		logger.Warn("Unknown prometheus metric type, defaulting to gauge", "metric", metricType, "type", strType)
		return prometheus.GaugeValue
	}
	return valueType
}

func cleanName(s string) string {
	s = strings.Replace(s, " ", "_", -1) // Remove spaces
	s = strings.Replace(s, "(", "", -1)  // Remove open parenthesis
	s = strings.Replace(s, ")", "", -1)  // Remove close parenthesis
	s = strings.Replace(s, "/", "", -1)  // Remove forward slashes
	s = strings.Replace(s, "*", "", -1)  // Remove asterisks
	s = strings.ToLower(s)
	return s
}

func metricNameSuffix(row map[string]string, metric, fieldToAppend string) string {
	if len(fieldToAppend) == 0 {
		return metric
	}
	return cleanName(row[fieldToAppend])
}
