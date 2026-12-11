---
title: Exporter Configuration
sidebar_position: 1
---

# Exporter Configuration

Configure the exporter with a YAML configuration file, specified with the `--config.file` argument or the `CONFIG_FILE` environment variable.

The configuration file contains the following options:

```yaml
# Example Oracle AI Database Metrics Exporter Configuration file.
# Environment variables of the form ${VAR_NAME} will be expanded.
# If you include a config value that contains a '$' character, escape that '$' with another '$', e.g.,
# "$test$pwd" => "$$test$$pwd"
# Otherwise, the value will be expanded as an environment variable.

# Example Oracle AI Database Metrics Exporter Configuration file.
# Environment variables of the form ${VAR_NAME} will be expanded.

# HTTP path for metrics, shared by all databases.
# metricsPath: /metrics

databases:
  ## Database connection information for the "default" database.
  default:
    ## Database username
    username: ${DB_USERNAME}
    ## Database password
    password: ${DB_PASSWORD}
    ## Database password file
    ## If specified, will load the database password from a file.
    # passwordFile: ${DB_PASSWORD_FILE}
    ## Database connection url
    url: localhost:1521/freepdb1

    ## Metrics query timeout for this database, in seconds
    queryTimeout: 5

    ## Database role
    # role: SYSDBA
    ## Path to Oracle AI Database wallet, if using wallet
    # tnsAdmin: /path/to/database/wallet

    ### Go SQL pool settings. See the driver-specific pooling behavior in Exporter Configuration.
    ## Maximum lifetime for a pooled connection before it is recycled
    connMaxLifetime: 30m
    ## Max open connections for this database using go-sql connection pool
    maxOpenConns: 10
    ## Max idle connections for this database using go-sql connection pool
    maxIdleConns: 10

    ## Optional OCI pool settings for godror. For the thin driver, positive
    ## poolMaxConnections and poolMinConnections override the Go SQL limits.
    # poolIncrement: 1
    # poolMaxConnections: 15
    # poolMinConnections: 15

    ## Arbitrary labels to add to each metric scraped from this database
    # labels:
    #   label_name1: label_value1
    #   label_name2: label_value2

metrics:
  ## Identify every exporter session in V$SESSION.CLIENT_INFO.
  ## Set enabled to false to leave CLIENT_INFO unchanged (both drivers).
  clientInfo:
    label: oracledb_exporter
    enabled: true
  ## The name of the database label applied to each metric. "database" by default.
  # databaseLabel: database
  ## How often to scrape metrics. If not provided, metrics will be scraped on request.
  # scrapeInterval: 15s
  ## Wait after a failed database health check or reconnect before probing that database again.
  ## Defaults to 5 minutes.
  # connectionBackoff: 5m
  ## Report how long the last scrape of each individual metric took.
  ## Disabled by default; adds one series per metric definition and database.
  # perMetricScrapeDuration:
  #   enabled: false
  ## Refresh metrics with a custom scrapeinterval in the background, serving their cached values
  ## instead of waiting for their queries. Disabled by default.
  # backgroundRefresh:
  #   enabled: false
  ## Path to default metrics file.
  default: default-metrics.toml
  ## Paths to any custom metrics files
  custom:
    - custom-metrics-example/custom-metrics.toml

# Optional custom log query definitions, loaded from YAML or TOML files.
#logStreams:
#  default: /etc/exporter/default-log-streams.yaml
#  custom:
#    - custom-log-streams-example/application-logs.yaml

log:
  # Log level: debug, info, warn, or error
  level: info
  # Log output format: logfmt or json
  format: logfmt
  # Path of log file
  destination: /opt/alert.log
  # Interval of log updates
  interval: 15s
  ## Set disable to 1 to disable logging
  # disable: 0

# Optionally configure the Prometheus web server
#web:
#  listenAddresses: [':9161']
#  systemdSocket: true|false
#  configFile: /path/to/webconfigfile
#  readHeaderTimeout: 10s
#  readTimeout: 30s
#  idleTimeout: 120s
```

From the exporter configuration file, you may optionally load database credentials from [OCI Vault](./oci-vault.md), [Azure Vault](./azure-vault.md), or [HashiCorp Vault](./hashicorp-vault.md).

### Database connection pools

Both drivers use the Go SQL pool. With godror, `maxOpenConns` and `maxIdleConns` set the Go SQL limits. For non-administrative connections, setting any of `poolIncrement`, `poolMaxConnections`, or `poolMinConnections` also enables the Oracle Client (OCI) session pool. Set `maxIdleConns: 0` if you want the Go SQL pool to return connections to the OCI pool after use. The Go SQL open connection limit still applies.

With the [go-oracledb thin driver](./go-oracledb.md), a positive `poolMaxConnections` overrides `maxOpenConns`, and a positive `poolMinConnections` overrides `maxIdleConns`. Both configure the Go SQL pool. The thin driver does not use `poolIncrement`.

### Database connection backoff

`metrics.connectionBackoff` sets how long the exporter waits after a database health check or reconnect fails before trying that database again. The default is `5m`, including after transient failures such as a brief network outage. If the database recovers during the wait, its metrics resume on a successful scrape after the wait expires. Other configured databases continue to be scraped independently.

### Database session identification

By default, the exporter sets `V$SESSION.CLIENT_INFO` to `oracledb_exporter` on every session for all configured databases, including replacement connections. This works with godror and [go-oracledb](./go-oracledb.md).

Use `metrics.clientInfo.label` to customize the marker. Set `metrics.clientInfo.enabled: false` to skip setting `CLIENT_INFO`. Omitting these settings uses the defaults shown above. When enabled, a session initialization error prevents that connection from entering service.

### Logging configuration

The optional `log` section configures alert log export and exporter process logging.

- `level`: Process log level. Accepted values are `debug`, `info`, `warn`, and `error`. Defaults to `info`.
- `format`: Process log output format. Accepted values are `logfmt` and `json`. Defaults to `logfmt`.
- `destination`: Base alert log file path. Defaults to `/log/alert.log`.
- `interval`: Interval between alert log updates. Defaults to `15s`.
- `disable`: Disable alert log export when set to `1`. Defaults to `0`.
- `perDatabaseFiles`: Write alert logs to per-database files. Defaults to `false`.

### Web server configuration

The optional `web` section configures the Prometheus Exporter Toolkit web server used by the exporter. These settings are passed directly to the toolkit, so you can use the same web server configuration patterns that are used by other Prometheus exporters.

```yaml
web:
  listenAddresses: [':9161']
  systemdSocket: false
  configFile: /etc/metrics-exporter/web-config.yml
  readHeaderTimeout: 10s
  readTimeout: 30s
  idleTimeout: 120s
```

The `web` properties are:

- `listenAddresses`: One or more addresses for the exporter HTTP server to bind to. For example, `[':9161']` listens on port `9161` on all interfaces.
- `systemdSocket`: Enables systemd socket activation. When set to `true`, systemd provides the listening socket.
- `configFile`: Path to a Prometheus Exporter Toolkit web configuration file. Configure TLS, basic authentication, and other supported web server features in this file.
- `readHeaderTimeout`: Maximum time to read request headers. Defaults to `10s`.
- `readTimeout`: Maximum time to read the full HTTP request. Defaults to `30s`.
- `idleTimeout`: Maximum time to wait for the next request on a keep-alive connection. Defaults to `120s`.

Configure web server security settings such as TLS and basic authentication through `web.configFile`. Those settings should be defined in the Prometheus Exporter Toolkit configuration file, not as exporter-specific properties in the main exporter config file.

For the supported web configuration file format, see the [Prometheus Exporter Toolkit web configuration documentation](https://github.com/prometheus/exporter-toolkit/blob/master/docs/web-configuration.md).

### Scrape on request vs. Scrape on interval

The metrics exporter has two scraping modes: scrape on request, and scrape on interval. By default, the metrics exporter scrapes metrics on request, when the `/metrics` endpoint is invoked.

To scrape metrics on a given interval, set the `metrics.scrapeInterval` property to a valid interval:

```yaml
metrics:
  # Metrics will be scraped every 30s.
  scrapeInterval: 30s
```

An individual metric may have its own scrape interval separate from the exporter's scrape interval. See the [metric schema](custom-metrics.md#metric-schema) for details on configuring per-metric scrape intervals.

### Background refresh

By default, a scrape waits for the query of every metric that is due, including metrics with their own `scrapeinterval`. A slow query can then make `/metrics` respond slower than the Prometheus scrape timeout. Prometheus treats that as a failed scrape, and every series of the exporter shows a gap.

Set `metrics.backgroundRefresh.enabled` to refresh metrics with their own `scrapeinterval` in the background instead:

```yaml
metrics:
  backgroundRefresh:
    enabled: true
```

When such a metric is due, the scrape returns its cached values and queues its query in the background. The next scrape after a successful refresh can return the new values. This works in both scraping modes. Metrics without their own `scrapeinterval` are still queried during the scrape.

With background refresh enabled:

- The age of a cached value depends on its `scrapeinterval`, when scrapes run, how long the query waits for a background slot, and how long the query takes. In scheduled mode, refreshed values become visible when a scheduled scrape reads and publishes them.
- After the exporter starts, such a metric appears after its first successful refresh returns samples.
- A failed refresh keeps the last successful values. The exporter reports the failure in `oracledb_exporter_last_scrape_error` and `oracledb_exporter_scrape_errors_total` and retries on the next scrape. Cached values can remain stale as long as refreshes keep failing.
- The exporter limits background refreshes per database to leave one connection available for foreground work under the tighter of its active connection pool limits. For this reason, each database needs at least 2 connections. The exporter refuses to start and rejects a changed config file when `maxOpenConns` or `poolMaxConnections` of a database is `1`.
- `oracledb_exporter_last_scrape_duration_seconds` and `oracledb_exporter_last_database_scrape_duration_seconds` only measure the scrape itself. Use [`oracledb_exporter_last_metric_scrape_duration_seconds`](../getting-started/default-metrics.md#per-metric-scrape-duration) to see how long background queries take.

Size the effective pool limit for the background concurrency you need and the database's session budget. Two effective connections allow one background refresh per database, and four allow three. When godror uses an OCI pool, the lower active limit controls background concurrency. With the thin driver, a positive `poolMaxConnections` sets the SQL pool limit. Increasing the effective limit can reduce queueing and increase database load. Leave capacity for ordinary scrapes and other workloads.

### Config file in a container image

To add your custom config file to a container image, you can layer the base exporter image and include that config:

```Dockerfile
FROM container-registry.oracle.com/database/observability-exporter:2.5.3
COPY my-exporter-config.yaml /
ENTRYPOINT ["/oracledb_exporter", "--config.file", "/my-exporter-config.yaml"]
```

### Dynamic Configuration

The exporter watches the config file, and will dynamically restart when this file changes (keeping the same PID). 

If the new config file is invalid or otherwise cannot be parsed, the exporter continues using the previous version of the config file, until a valid config file is supplied.
