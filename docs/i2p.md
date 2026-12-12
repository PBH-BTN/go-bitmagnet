# I2P 采集

MagnetHarvester 通过 [SAM](https://i2p.net/en/docs/api/samv3/) 连接一个 I2P Router，在同一个长期会话中处理 `scope=i2p` 的导入任务。首次启动时生成独立的 Ed25519 Destination，私钥保存在 `i2p.identity_file`。重启时复用该文件，勿公开、提交到 Git 或让多个实例同时加载同一私钥。

## 启动

**已有 Router**　启用 SAM，并让应用能访问其 TCP 服务。下面是合并到 [config.example.yml](../config.example.yml) 对应位置的配置。仅运行 I2P 时关闭公网爬虫，保留其元数据大小和文件保留阈值。

```yaml
crawler:
  enabled: false
i2p:
  enabled: true
  router:
    mode: external
    implementation: java-i2p
  sam:
    address: "127.0.0.1:7656"
  identity_file: ./data/i2p/destination.key
  trackers: []
  dht:
    enabled: false
```

```powershell
.\bin\magnet-harvester.exe --config config.yml config check
.\bin\magnet-harvester.exe --config config.yml run
```

**随 Compose 管理 Router**　在项目根目录的 `.env` 配置 `MH_SERVER_TOKEN` 和 `CLICKHOUSE_PASSWORD`。仅使用 I2P 时另设 `MH_CRAWLER_ENABLED=false`。通过 [Compose 覆盖文件](../deploy/i2p/compose.override.yml) 启动 Java I2P，它和应用共享网络命名空间。`router.mode=managed` 标注部署方式，Router 的生命周期由 Compose 管理。SAM 只在共享的回环地址监听，ClickHouse 仍通过宿主网络直连。

```sh
docker compose -f compose.yml -f deploy/i2p/compose.override.yml up -d --build
docker compose -f compose.yml -f deploy/i2p/compose.override.yml logs -f harvester i2p
```

SAM 连接断开时，采集器会尝试把正在处理的磁力链接放回有界队列，主进程约 10 秒后重新建立会话。队列已满或进程退出时，未完成的网络任务可能需要重新提交。Router 的 SAM 握手成功仅表示控制服务可达，仍需用真实的 I2P 元数据完成端到端验证。

## 导入与查询

以下 PowerShell 示例从环境变量读取 API 令牌和一条磁力链接。请将 `MH_I2P_MAGNET` 设为有权限索引的实际 I2P 链接，例如带 `tr=http%3A%2F%2Ftracker.example.i2p%2Fannounce` 或 `x.pe=peer.example.i2p` 的磁力链接。这里的域名仅作格式示意。

```powershell
$headers = @{ Authorization = "Bearer $env:MH_SERVER_TOKEN" }
Invoke-RestMethod -Method Post -Uri 'http://127.0.0.1:8080/api/import?scope=i2p' -Headers $headers -ContentType 'text/plain; charset=utf-8' -Body $env:MH_I2P_MAGNET
Invoke-RestMethod -Uri 'http://127.0.0.1:8080/api/search?scope=i2p' -Headers $headers
```

务必指定 `scope=i2p`。省略时按公网任务处理。`202` 表示导入已受理，可稍后按哈希查询 `/api/torrents/{hash}?scope=i2p`。仅提交哈希时，需要预先配置 `i2p.trackers` 或可用的 I2P DHT 引导节点。

- 依次尝试磁力链接中的 `x.pe`、链接及配置中的 HTTP I2P Tracker，最后才使用可选 DHT。只使用 SAM 命名服务、I2P Destination 和 `.i2p` 主机，不跟随 Tracker 重定向，不使用公网 Peer 或代理。Tracker 会收到此应用的公开 Destination 和目标哈希。
- 支持 [I2P 紧凑和非紧凑 Peer 列表](https://i2p.net/en/docs/applications/bittorrent/)。协商 `i2p_pex` 后，可在元数据交换期间读取 `added` 中的 32 字节 Destination 摘要，当前 Peer 失败时用它们补充本次查找。不会向其他 Peer 发布地址。
- 每个会话串行处理，单条任务最多尝试 4 个 Tracker 和 8 个不同的 Peer，超时 3 分钟。校验得到 `private=1` 时立即停止查找，不自动入库。`.torrent` 文件可由用户直接导入。当前不提供做种、入站 Peer 服务、UDP Tracker 或自动遍历 I2P 全网的功能。

## 可选 DHT

要求支持 SAM 3.3 PRIMARY 的 Router。子会话 STREAM 负责 Peer 连接，DATAGRAM 发送签名查询，RAW 接收回复。以下配置放在 `i2p` 下，把示例节点和端口替换为已知有效的引导节点及其 **I2P 查询端口**。

```yaml
sam:
  address: "127.0.0.1:7656"
  udp_port: 7655
dht:
  enabled: true
  port: 48981
  bootstrap_nodes: ["node.example.i2p:6500"]
```

`dht.port` 是应用的 I2P 查询端口，回复使用该值加一。`sam.udp_port` 是 Router 接收 SAM 数据报的端口。应用另开一个临时 UDP 端口接收 Router 的回送数据，默认通知 Router 使用 SAM TCP 连接的本地 IP。跨网络部署时，`sam.callback_host` 可指定 Router 能够访问的应用 IP，且该临时端口必须可达。SAM 传递私钥，建议同机部署并限制访问。

当前支持针对已知哈希的 `get_peers`，可跟随 I2P 专用的 54 字节节点记录。引导节点需显式配置。运行 `go test ./internal/i2p` 可复现隔离的模拟 SAM、HTTP Tracker、PEX、会话中断、私有种子和 DHT 测试，不连接公网。
