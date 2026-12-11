---
title: Kubernetes
sidebar_position: 3
---

# Kubernetes

You can run the exporter in Kubernetes using provided manifests.

Create the resources in the same Kubernetes namespace. The examples use `exporter`. If you use a different namespace, update the commands and manifests to match.

### Create a secret with credentials for connecting to the Oracle AI Database

Create a secret with the Oracle AI Database user and password that the exporter should use to connect to the database using this command.  You must specify the correct user and password for your environment.  This example uses `pdbadmin` as the user and `<your-password>` as the password:

```bash
kubectl create secret generic db-secret \
    --from-literal=username=pdbadmin \
    --from-literal=password='<your-password>' \
    -n exporter
```

### Create a ConfigMap for the required exporter configuration file

The sample deployment requires the `metrics-exporter-config` ConfigMap. It reads the `metrics-exporter-config.yaml` key at `/config/metrics-exporter-config.yaml`.

```bash
kubectl create cm metrics-exporter-config \
    --from-file=metrics-exporter-config.yaml \
    -n exporter
```

### Configure the wallet mount

The sample deployment mounts the `db-metrics-tns-admin` ConfigMap and uses a TNS alias. For a wallet connection, run this command from the wallet directory.

```bash
kubectl create cm db-metrics-tns-admin \
    --from-file=cwallet.sso \
    --from-file=ewallet.p12 \
    --from-file=ewallet.pem \
    --from-file=keystore.jks \
    --from-file=ojdbc.properties \
    --from-file=sqlnet.ora \
    --from-file=tnsnames.ora \
    --from-file=truststore.jks \
    -n exporter
```

For a connection without a wallet, remove the `tns-admin` volume and mount and the `TNS_ADMIN` environment entry from the sample manifest. Set `DB_CONNECT_STRING` to a reachable Easy Connect address such as `db.example.com:1521/FREEPDB1`, and omit any wallet-specific `tnsAdmin` setting from the exporter configuration.

### Create a config map for your metrics definition file (optional)

If you have defined any [custom metrics](../configuration/custom-metrics.md), you must create a config map for the metrics definition file.  For example, if you created a configuration file called `txeventq-metrics.toml`, then create the config map with this command:

```bash
kubectl create cm db-metrics-txeventq-exporter-config \
    --from-file=txeventq-metrics.toml \
    -n exporter
```

### Deploy the Oracle AI Database Observability exporter

A sample Kubernetes manifest is provided [here](https://github.com/oracle/oracle-db-appdev-monitoring/blob/main/kubernetes/metrics-exporter-deployment.yaml).  You must edit this file to set the namespace you wish to use, the database connect string to use, and if you have any custom metrics, you will need to uncomment and customize some sections in this file.  Before applying the manifest, replace the sample image reference with the published digest for the exporter release you intend to run.

Once you have made the necessary updates, apply the file to your cluster using this command:

```bash
kubectl apply -f metrics-exporter-deployment.yaml
```

The sample deployment runs with a non-root pod and container security context, a read-only root filesystem, and a writable `/tmp` volume for temporary files.

You can check the deployment was successful and monitor the exporter startup with this command:

```bash
kubectl get pods -n exporter -w
```

You can view the exporter's logs with this command:

```bash
kubectl logs -f svc/metrics-exporter -n exporter
```

### Create a Kubernetes service for the exporter

Create a Kubernetes service to allow access to the exporter pod(s).  A sample Kubernetes manifest is provided [here](https://github.com/oracle/oracle-db-appdev-monitoring/blob/main/kubernetes/metrics-exporter-service.yaml).  You may need to customize this file to update the namespace.

Once you have made any necessary udpates, apply the file to your cluster using this command:

```bash
kubectl apply -f metrics-exporter-service.yaml
```

### Create a Kubernetes service monitor

Create a Kubernetes service monitor to tell Prometheus (for example) to collect metrics from the exporter.  A sample Kubernetes manifest is provided [here](https://github.com/oracle/oracle-db-appdev-monitoring/blob/main/kubernetes/metrics-service-monitor.yaml).  You may need to customize this file to update the namespace.

Once you have made any necessary udpates, apply the file to your cluster using this command:

```bash
kubectl apply -f metrics-service-monitor.yaml
```

### Create a NetworkPolicy for metrics ingress

Create a Kubernetes NetworkPolicy to limit ingress to the exporter metrics port.  A sample Kubernetes manifest is provided [here](https://github.com/oracle/oracle-db-appdev-monitoring/blob/main/kubernetes/metrics-exporter-network-policy.yaml).  The sample allows TCP ingress on port `9161` from pods in the same namespace; update the selectors if your Prometheus deployment scrapes from a different namespace.

```bash
kubectl apply -f metrics-exporter-network-policy.yaml
```

### Configure a Prometheus target (optional)

You may need to update your Prometheus configuration to add a target.  If so, you can use this example job definition as a guide:

```yaml
  - job_name: 'oracle-exporter'
    metrics_path: '/metrics'
    scrape_interval: 15s
    scrape_timeout: 10s
    static_configs:
    - targets: 
      - metrics-exporter.exporter.svc.cluster.local:9161
```
