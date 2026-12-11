// Copyright (c) 2026, Oracle and/or its affiliates.
// Licensed under the Universal Permissive License v 1.0 as shown at https://oss.oracle.com/licenses/upl.

package collector

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"google.golang.org/protobuf/proto"
)

const scheduledTestMetricName = "oracledb_test_value"

var errTestQueryFailed = errors.New("query failed")

// A scheduled scrape holds the scrape lock for as long as its slowest query runs. Collect must keep
// serving the last completed snapshot meanwhile; otherwise /metrics requests exceed the Prometheus
// scrape timeout and every series of the target shows a gap.
func TestCollectDoesNotWaitForScheduledScrapeInProgress(t *testing.T) {
	exporter, gate := newGatedExporter(t, time.Hour)
	gate.value.Store("1")
	exporter.doScrape(context.Background(), time.Now())
	previous := collectScheduledValues(exporter)
	if got, ok := previous[scheduledTestMetricName]; !ok || got != 1 {
		t.Fatalf("expected the first scheduled scrape to publish %s=1, got %v", scheduledTestMetricName, previous)
	}

	gate.value.Store("2")
	gate.hold.Store(true)
	scrapeDone := make(chan struct{})
	go func() {
		defer close(scrapeDone)
		exporter.doScrape(context.Background(), time.Now())
	}()
	select {
	case <-gate.started:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the scheduled scrape to start its query")
	}

	collected := make(chan map[string]float64, 1)
	go func() { collected <- collectScheduledValues(exporter) }()
	select {
	case during := <-collected:
		if len(during) != len(previous) {
			t.Fatalf("expected the complete previous snapshot while a scrape is in progress, got %v, want %v", during, previous)
		}
		for name, want := range previous {
			if got, ok := during[name]; !ok || got != want {
				t.Fatalf("metric %s changed before the new scrape completed: got %v, want %v", name, got, want)
			}
		}
	case <-time.After(time.Second):
		t.Fatal("Collect blocked on the scheduled scrape in progress")
	}

	gate.open()
	select {
	case <-scrapeDone:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the scheduled scrape to finish")
	}
	if got := collectScheduledValues(exporter)[scheduledTestMetricName]; got != 2 {
		t.Fatalf("expected the completed scrape to publish %s=2, got %v", scheduledTestMetricName, got)
	}
}

func TestScheduledSnapshotPreservesCounterLabelsAndCreationTime(t *testing.T) {
	exporter, database := newTestScheduledExporter(t, time.Hour)
	counter := exporter.scrapeErrors.WithLabelValues("test", database.Name)
	counter.Inc()
	var original dto.Metric
	if err := counter.Write(&original); err != nil {
		t.Fatal(err)
	}
	expected := proto.CloneOf(&original)
	if len(expected.GetLabel()) != 2 || expected.GetCounter().GetCreatedTimestamp() == nil {
		t.Fatalf("counter fixture lacks labels or creation time: %s", expected)
	}
	exporter.doScrape(context.Background(), time.Now())
	for _, sample := range exporter.latestScrapeResults() {
		if sample.Desc() != counter.Desc() {
			continue
		}
		counter.Inc()
		var output dto.Metric
		if err := sample.Write(&output); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(&output, expected) {
			t.Fatalf("snapshot changed after counter update: got %s, want %s", &output, expected)
		}
		*output.GetLabel()[0].Value = "changed"
		if err := sample.Write(&output); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(&output, expected) {
			t.Fatalf("writing a sample exposed the snapshot's labels: got %s, want %s", &output, expected)
		}
		return
	}
	t.Fatal("scheduled snapshot omitted the labeled scrape error counter")
}

func TestCancelActiveMetricQuery(t *testing.T) {
	for _, mode := range []struct {
		name     string
		interval time.Duration
	}{
		{name: "scheduled", interval: time.Hour},
		{name: "on demand"},
	} {
		t.Run(mode.name, func(t *testing.T) {
			exporter, gate := newGatedExporter(t, mode.interval)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode.interval == 0 {
				exporter.ctx = ctx
			}
			gate.hold.Store(true)
			done := make(chan struct{})
			t.Cleanup(func() {
				gate.open()
				<-done
			})
			go func() {
				defer close(done)
				if mode.interval > 0 {
					exporter.RunScheduledScrapes(ctx)
					return
				}
				collectScheduledValues(exporter)
			}()
			select {
			case <-gate.started:
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for the metric query to start")
			}
			cancel()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("metric query stayed blocked after cancellation")
			}
		})
	}
}

func newGatedExporter(t *testing.T, interval time.Duration) (*Exporter, *queryGate) {
	t.Helper()
	exporter, database := newTestScheduledExporter(t, interval)
	gate := newQueryGate()
	session := sql.OpenDB(gatedQueryConnector{gate: gate})
	t.Cleanup(func() {
		gate.open()
		_ = session.Close()
	})
	database.Session = session
	if err := database.WarmupConnectionPool(testLogger(), time.Hour); err != nil {
		t.Fatalf("expected test database warmup to succeed, got %v", err)
	}
	return exporter, gate
}

// collectScheduledValues runs Collect and returns the value of every gauge and counter, keyed by
// metric name.
func collectScheduledValues(exporter *Exporter) map[string]float64 {
	ch := make(chan prometheus.Metric)
	done := make(chan map[string]float64, 1)
	go func() {
		values := map[string]float64{}
		for metric := range ch {
			var m dto.Metric
			if err := metric.Write(&m); err != nil {
				continue
			}
			name := fqNameOf(metric.Desc())
			switch {
			case m.Gauge != nil:
				values[name] = m.GetGauge().GetValue()
			case m.Counter != nil:
				values[name] = m.GetCounter().GetValue()
			default:
				values[name] = 0
			}
		}
		done <- values
	}()
	exporter.Collect(ch)
	close(ch)
	return <-done
}

func fqNameOf(desc *prometheus.Desc) string {
	const marker = `fqName: "`
	s := desc.String()
	start := strings.Index(s, marker)
	if start < 0 {
		return s
	}
	start += len(marker)
	end := strings.IndexByte(s[start:], '"')
	if end < 0 {
		return s
	}
	return s[start : start+end]
}

// queryGate lets a test hold database queries open, simulating a slow scheduled scrape.
type queryGate struct {
	hold         atomic.Bool
	fail         atomic.Bool
	failAfterRow atomic.Bool
	empty        atomic.Bool
	queries      atomic.Int64
	value        atomic.Value
	started      chan struct{}
	release      chan struct{}
	releaseOnce  sync.Once
}

func newQueryGate() *queryGate {
	return &queryGate{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
}

func (g *queryGate) open() {
	g.releaseOnce.Do(func() { close(g.release) })
}

type gatedQueryConnector struct {
	gate *queryGate
}

func (c gatedQueryConnector) Connect(context.Context) (driver.Conn, error) {
	return gatedQueryConn{gate: c.gate}, nil
}

func (gatedQueryConnector) Driver() driver.Driver { return testQueryDriver{} }

type gatedQueryConn struct {
	testQueryConn
	gate *queryGate
}

func (c gatedQueryConn) QueryContext(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	c.gate.queries.Add(1)
	if c.gate.hold.Load() {
		select {
		case c.gate.started <- struct{}{}:
		default:
		}
		select {
		case <-c.gate.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if c.gate.fail.Load() {
		return nil, errTestQueryFailed
	}
	value, _ := c.gate.value.Load().(string)
	rows := &valueRows{value: value, read: c.gate.empty.Load()}
	if c.gate.failAfterRow.Load() {
		rows.err = errTestQueryFailed
	}
	return rows, nil
}

// valueRows returns a single row with the given value column.
type valueRows struct {
	value string
	read  bool
	err   error
}

func (r *valueRows) Columns() []string { return []string{"value"} }

func (r *valueRows) Close() error { return nil }

func (r *valueRows) Next(dest []driver.Value) error {
	if r.read {
		if r.err != nil {
			return r.err
		}
		return io.EOF
	}
	r.read = true
	dest[0] = r.value
	return nil
}
