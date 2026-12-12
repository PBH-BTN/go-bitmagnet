# MagnetHarvester

一个用 Go 和 ClickHouse 实现的自托管 BitTorrent 元数据索引器。可以从公网 DHT 发现种子，也可以导入 .torrent、磁力链接或逐行 JSON。程序不下载种子中的文件内容。

**首版实现**　已接通主动 DHT 采样、BEP 9 元数据获取、v1/v2/Hybrid 校验、文件类型分类、批量写入、搜索、HTTP API 与中文 WebUI。I2P 单独处理指定种子的查找。网络实测边界见下文。

[出口配置](docs/network.md) · [I2P 节点](docs/i2p.md) · [WebUI 与 API](docs/api.md) · [设计与上游源码对照](docs/design.md) · [配置示例](config.example.yml)

## 在本机启动

需要一个能使用原生 TCP 和文本索引的 ClickHouse，开发验证使用 26.3。默认连接 `127.0.0.1:9000`，数据库 `magnet`。首次启动会尝试建库建表。受限用户可让管理员先执行 `migrate`，运行账号还需能执行启动时的幂等建表检查。

```powershell
Copy-Item config.example.yml config.yml
$env:MH_CLICKHOUSE_ADDRESS = 'ch.example.net:9440'
$env:MH_CLICKHOUSE_TLS = 'true'
$env:MH_CLICKHOUSE_USERNAME = 'indexer'
$env:MH_CLICKHOUSE_PASSWORD = '<替换为实际密码>'
# 先只导入本地文件，验证数据库和检索。准备好出口后再打开公网采集。
$env:MH_CRAWLER_ENABLED = 'false'
.\bin\magnet-harvester.exe --config config.yml config check
.\bin\magnet-harvester.exe --config config.yml run
```

打开 [http://127.0.0.1:8080](http://127.0.0.1:8080)，导入一个 .torrent，等待元数据批次发送后即可按名称或哈希搜索。导入磁力或 JSON 线索时，仅保存提示并投递给对应采集器。元数据校验成功后才进入搜索结果。禁用网络采集时可以直接导入 .torrent。

默认启用公网采集，`dht` 和 `metadata` 都是直连。希望全程经代理时，在首次启用采集前显式设置这两条路由。`network check` 检查配置、初始化出口和打开数据报端点，不会用公网探测来判断出口可达性。

## Docker Compose

在项目根目录新建 `.env`，设置不同的随机服务令牌与数据库密码。下面的 PowerShell 示例仅在文件不存在时创建。

```powershell
if (!(Test-Path -LiteralPath .env)) {
    @(
        "MH_SERVER_TOKEN=$([guid]::NewGuid().ToString('N'))"
        "CLICKHOUSE_PASSWORD=$([guid]::NewGuid().ToString('N'))"
        "MH_CRAWLER_ENABLED=false"
    ) | Set-Content -LiteralPath .env -Encoding ascii
}
docker compose up -d --build
docker compose logs -f harvester
```

`compose.yml` 提供本地 ClickHouse，数据库端口不对宿主机发布。WebUI 仅向宿主机回环地址发布 8080，使用 `.env` 中的服务令牌。要覆盖容器内配置，可将 `./config.yml:/app/config.yml:ro` 添加到 harvester 的 volumes 并同步挂载需要的密钥。Compose 中显式传入的环境变量优先于配置文件。需要受管 Java I2P Router 时使用[附加 Compose 文件](deploy/i2p/README.md)。

## 缓存和数据库通信

配置文件默认为当前目录的 `config.yml`。环境变量采用 `MH_` 前缀和大写路径，覆盖 YAML，YAML 覆盖内置值。命名出口先在 YAML 声明，再通过 `MH_NETWORK_ROUTES_DHT`、`MH_NETWORK_ROUTES_METADATA` 或 `MH_NETWORK_TRANSPORTS_TAIL_EXIT_NODE` 等变量选择或覆盖。

| 参数 | 默认值 | 作用 |
|---|---:|---|
| `MH_CACHE_KNOWN_HASH_CAPACITY` | 1000000 | 已确认哈希别名 LRU 容量 |
| `MH_CACHE_PENDING_HASH_CAPACITY` | 50000 | 采集认领上限及每个普通写入流的待发送键上限 |
| `MH_CACHE_FAILED_HASH_CAPACITY` | 100000 | 带冷却期的失败键数量 |
| `MH_CACHE_ACTIVITY_CAPACITY` | 200000 | 已聚合但未确认的活跃键上限 |
| `MH_WRITER_FLUSH_INTERVAL_MS` | 5000 | 从当前批最早入队的键开始计时 |
| `MH_WRITER_BATCH_SIZE` | 10000 | 每个流累计的不同键数量 |
| `MH_WRITER_MAX_BATCH_BYTES` | 33554432 | 单批编码数据预算，单项过大时拒绝 |
| `MH_WRITER_ACTIVITY_FLUSH_INTERVAL_MS` | 60000 | 活跃时间单独发送的间隔 |
| `MH_WRITER_ACTIVITY_BATCH_SIZE` | 50000 | 活跃时间独立批量阈值 |
| `MH_WRITER_WAL_MAX_SIZE_MB` | 4096 | 本地未确认数据的逻辑字节上限，实际数据库文件另有页和索引开销 |

任一时间、条数或字节阈值到达即封批，容量紧张和正常关机也会提前发送。X 毫秒约束排队时间，无法保证故障时也在 X 毫秒内远程确认。每批通过 ClickHouse Native 连接池同步发送一次 INSERT，默认采用 LZ4。采集判重只看本机状态，缓存淘汰和跨实例可能产生重复采集。

- 建表与写入实现见 [schema.sql](internal/storage/clickhouse/schema.sql)。主表按网络范围及原始 info 的 SHA-256 排序。`ReplacingMergeTree(retained)` 优先保留较完整的目录前缀，查询用 FINAL 处理尚未合并的版本。v1 别名由服务器端物化视图生成，活跃时间按来源聚合，人数估计单独写入。
- 每批在本地 bbolt 持久队列中按键合并。网络失败会退避重试。已确认的旧批次不会删掉发送期间到达的新版本。默认目录为 `./data/wal`，运行实例必须独占该目录。不要在有积压时清理它。数据库地址或库名变化会使用不同的子目录。
- `cache.persistent` 在正常关机时保存本地已知哈希快照。若数据库在原地址重置，停机后只清理相应 `known.jsonl`，保留 `outbox.db`。导入和发现写入成功以本机队列接收为准。未校验的网络任务只在内存中调度，重启后可能需要重新投递提示。
- ClickHouse 固定使用宿主机网络，连接池与所有采集出口隔离。TLS 开启时校验证书。全局系统路由、透明代理和外置 VPN 仍由运维环境控制。
- 搜索默认使用公网范围，同一条种子在 I2P 中单独建档。私有种子不由爬虫对外查找。显式导入的私有元数据在相应范围可见，服务令牌持有者可以访问两个范围。

## 构建和验证

使用 `go.mod` 指定的 Go 版本或更新版本。前端产物已随源码提供。修改前端后在 `internal/httpapi/web` 执行 `npm ci` 和 `npm run build`。

```powershell
go build -trimpath -o bin/magnet-harvester.exe ./cmd/magnet-harvester
go test ./...
go vet ./...
# 以下可选集成测试只使用一次性测试实例。会创建并删除独立的随机测试库。
$env:MH_TEST_CH_ADDRESS = '127.0.0.1:9000'
$env:MH_TEST_CH_PASSWORD = '<测试实例密码>'
go test -count=1 -v ./internal/storage/clickhouse
```

Linux 可用 `go build -trimpath -o bin/magnet-harvester ./cmd/magnet-harvester`。`-tags light` 构建不包含 WireGuard 与 Tailscale。迁移和修复子命令分别是 `migrate` 和 `repair-aliases`，后者扫描整个主表并重写 v1 映射，在物化视图缺失期间曾有写入时按需执行。

已有 Linux 可执行文件时，还可以使用 Dockerfile 的预构建模式。以下命令在 Windows PowerShell 上交叉编译 Linux amd64 后打包，容器内不必再次下载 Go 依赖。

```powershell
$env:GOOS = 'linux'
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '0'
go build -trimpath -ldflags='-s -w' -o bin/magnet-harvester-linux-amd64 ./cmd/magnet-harvester
docker build --build-arg ARTIFACT_STAGE=prebuilt -t magnet-harvester:local .
docker run --rm --network none magnet-harvester:local config check
```

## 目前的边界

- 公网实现主动查询与 DHT scrape，不充当公开入站 DHT 服务器。I2P 由 SAM Router 参与网络，应用在收到指定哈希后查找，未实现自主 I2P 全网采样。
- 搜索覆盖名称、哈希、类别和大小。文件列表默认保存前 100 项，未保存分片哈希，无法由数据库恢复原始 .torrent。GraphQL 和 Torznab 只实现 [API 文档](docs/api.md) 中列出的子集。
- 上游相似功能的完整分类工作流、外部影视信息增强、管理端重分类、标签与删除、多用户权限和亿级容量测试仍待完成。公网真实代理、真实 Tailscale Exit Node 和 I2P 互通须在相应网络环境中验证。
