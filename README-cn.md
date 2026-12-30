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

# 介绍

从 S-UI 的 SQLite 数据库读取用户流量和协议历史。NetViz 可直接请求导出器的 HTTP 或 HTTPS 接口，无需部署 Prometheus 服务端。

实现效果：

![](./pic/a.png)

在s-ui中：

![](./pic/b.png)

# 使用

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

导出器以只读方式打开 `/usr/local/s-ui/db/s-ui.db`，可通过 `--db-path=/path/to/s-ui.db` 修改。请确保服务账号可以读取数据库及其 WAL 和 SHM 文件。

默认监听地址仍为 `:9100`。示例使用本地回环地址的 9103 端口，方便与 node_exporter 共存。两个接口都涉及用户流量数据。远程访问时请通过 `--web.config.file=web-config.yml` 为它们统一配置 [TLS 和认证](https://github.com/prometheus/exporter-toolkit/blob/master/docs/web-configuration.md)。

## 用户指标

`GET /metrics` 保留上面的两个累计流量指标。S-UI 切换计费周期时可能重置计数，同时提供以下指标。

| 指标 | 含义 |
| --- | --- |
| `sui_client_quota_bytes{name}` | 用户流量额度，单位为字节，0 表示不限量 |
| `sui_client_expiry_timestamp_seconds{name}` | 用户到期时间，单位为 Unix 秒，0 表示未设置 |
| `sui_scrape_success` | 本次用户数据读取成功为 1，失败为 0。没有用户也算成功 |
| `sui_last_success_timestamp_seconds` | 最近一次成功读取用户数据的 Unix 秒数，启动后尚未成功时为 0 |

旧版数据库若缺少额度或到期时间字段，导出器会省略对应指标。读取失败时只返回采集状态，采集端应将此时段标为缺失。

## 协议流量历史

```shell
curl 'http://127.0.0.1:9103/api/v1/traffic?since=1700000000&limit=1'
```

```json
{"points":[{"ts":1700000040,"resource":"inbound","tag":"example","type":"vless","up":512,"down":1024}],"nextSince":1700000100}
```

- `since` 指定起始时间，单位为 Unix 秒，包含该时刻，默认为 0。`limit` 按时间戳个数分页，默认 120，取值 1 至 1440。每页最多 8192 个点，同一时间戳的记录始终在同一页。
- `nextSince` 大于 0 时将它作为下一页的 `since`，等于 0 时本次读取完成。下一次采集从最近保存的 `ts` 开始，按服务器、时间戳、资源和标签覆盖写入，避免重复计算仍在更新的时间段。
- `ts` 对应 S-UI 统计时段的起点，`up` 和 `down` 分别是该时段的上传和下载字节数。`resource` 区分入站 `inbound` 和出站 `outbound`，两种口径不应相加。`type` 使用同标签的当前协议，查不到时为空字符串。接口仅返回入站和出站统计，不包含用户记录与连接配置。
- 统计间隔和历史保留时间取决于 S-UI。数据库缺少统计表时返回 HTTP 503，参数无效时返回 400，单个时间戳超过页容量时返回 422。

# 感谢

![JetBrains Logo (Main) logo](https://resources.jetbrains.com/storage/products/company/brand/logos/jb_beam.svg)
