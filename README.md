<h3 align="center">s-ui Traffic Exporter</h3>
<div align="center">

[![GitHub stars](https://img.shields.io/github/stars/itning/s-ui-traffic-exporter.svg?style=social&label=Stars)](https://github.com/itning/s-ui-traffic-exporter/stargazers)
[![GitHub forks](https://img.shields.io/github/forks/itning/s-ui-traffic-exporter.svg?style=social&label=Fork)](https://github.com/itning/s-ui-traffic-exporter/network/members)
[![GitHub watchers](https://img.shields.io/github/watchers/itning/s-ui-traffic-exporter.svg?style=social&label=Watch)](https://github.com/itning/s-ui-traffic-exporter/watchers)
[![GitHub followers](https://img.shields.io/github/followers/itning.svg?style=social&label=Follow)](https://github.com/itning?tab=followers)


</div>

<div align="center">

[![GitHub issues](https://img.shields.io/github/issues/itning/s-ui-traffic-exporter.svg)](https://github.com/itning/s-ui-traffic-exporter/issues)
[![GitHub license](https://img.shields.io/github/license/itning/s-ui-traffic-exporter.svg)](https://github.com/itning/s-ui-traffic-exporter/blob/master/LICENSE)
[![GitHub last commit](https://img.shields.io/github/last-commit/itning/s-ui-traffic-exporter.svg)](https://github.com/itning/s-ui-traffic-exporter/commits)
[![GitHub repo size in bytes](https://img.shields.io/github/repo-size/itning/s-ui-traffic-exporter.svg)](https://github.com/itning/s-ui-traffic-exporter)
[![Hits](https://hitcount.itning.com?u=itning&r=s-ui-traffic-exporter)](https://github.com/itning/hit-count)

</div>

---

[中文](README-cn.md)

# Introduction

Read S-UI client counters and protocol traffic history directly from SQLite. NetViz can query the exporter over HTTP or HTTPS without running a Prometheus server.

Implementation effect:

![](./pic/a.png)

In s-ui:

![](./pic/b.png)

# Usage

```shell
go build -o s-ui-traffic-exporter .
./s-ui-traffic-exporter --web.listen-address=127.0.0.1:9103
```

```text
# HELP name_traffic_download_bytes_total Total bytes downloaded by each name.
# TYPE name_traffic_download_bytes_total counter
name_traffic_download_bytes_total{enable="true",name="zGZuZfFc"} 1.819867959e+09
# HELP name_traffic_upload_bytes_total Total bytes uploaded by each name.
# TYPE name_traffic_upload_bytes_total counter
name_traffic_upload_bytes_total{enable="true",name="zGZuZfFc"} 7.16911518e+08
```

The exporter opens `/usr/local/s-ui/db/s-ui.db` read-only. Set `--db-path=/path/to/s-ui.db` to change it. Give the service access to the live database and its SQLite WAL and SHM files.

The default listener remains `:9100`. The example uses a separate loopback port to coexist with node_exporter. Both endpoints expose private usage data. For remote access configure TLS and authentication with [exporter-toolkit](https://github.com/prometheus/exporter-toolkit/blob/master/docs/web-configuration.md) using `--web.config.file=web-config.yml`.

## Metrics

`GET /metrics` keeps the two client counters shown above. S-UI can reset them during a billing cycle change. The following gauges are also available.

| Metric | Meaning |
| --- | --- |
| `sui_client_quota_bytes{name}` | S-UI client quota in bytes, zero for unlimited |
| `sui_client_expiry_timestamp_seconds{name}` | Expiry in Unix seconds, zero if unset |
| `sui_scrape_success` | 1 for a complete client read, including an empty table, 0 on failure |
| `sui_last_success_timestamp_seconds` | Latest successful client read in Unix seconds, zero until the first success after startup |

If the database lacks a quota or expiry column, its gauge is omitted. On read failure the exporter omits client metrics. A failed read is a gap in the data.

## Protocol history

```shell
curl 'http://127.0.0.1:9103/api/v1/traffic?since=1700000000&limit=1'
```

```json
{"points":[{"ts":1700000040,"resource":"inbound","tag":"example","type":"vless","up":512,"down":1024}],"nextSince":1700000100}
```

- `since` is inclusive in Unix seconds and defaults to 0. `limit` counts distinct timestamps, defaults to 120, and accepts 1 through 1440. Each page fits up to 8192 points and always includes complete timestamps.
- Pass a positive `nextSince` as the next `since`. Zero marks the end of available history. On the next poll, query again from the latest stored `ts` and replace the values for each server, timestamp, resource and tag. S-UI may still be adding bytes to that bucket.
- `ts` marks the start of an S-UI bucket. `up` and `down` contain its byte totals. `resource` separates `inbound` and `outbound`. Keep their totals separate to avoid double counting. The current protocol is resolved by tag. Missing metadata yields an empty `type`. User records and connection settings are excluded.
- S-UI controls bucket duration and retention. Existing history is limited to its retained rows. A missing stats table returns HTTP 503. Invalid queries return 400. A single timestamp exceeding the point cap returns 422.

# Acknowledgments

![JetBrains Logo (Main) logo](https://resources.jetbrains.com/storage/products/company/brand/logos/jb_beam.svg)
