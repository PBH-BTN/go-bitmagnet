# MagnetHarvester 设计与实施计划

**设计基线 · 2026-12-12**　对照 [bitmagnet main 的 e31b30d](https://github.com/bitmagnet-io/bitmagnet/tree/e31b30d7351c269dc801876f92ebc59d31fee545)。本文保留设计目标与上游研究记录。首版实现、已知限制和启动步骤见 [README](../README.md)，可直接使用的配置见 [config.example.yml](../config.example.yml)。

当前实现将两种索引隔离。完整模式将文件路径和大小存为同一行的数组，提供[分类与外部增强](classifier.md)、分面搜索和批量管理。基本模式只写名称、哈希和总大小，按网络范围隔离。待发送批次使用本地 bbolt 事务队列，内存保留已知、待处理和冷却状态。采集时没有逐条远程查询。两种模式共用[鉴权](access.md)和 [Vue 控制台](ui.md)。

下文保留最初的架构提案和 SQL 实验。实际表结构见 [schema.sql](../internal/storage/clickhouse/schema.sql) 和 [basic.go](../internal/storage/clickhouse/basic.go)，实际配置以 [config.example.yml](../config.example.yml) 为准。

[源码对照](#upstream) · [存储模型](#storage) · [批量写入](#batch) · [网络出口](#network) · [配置示例](#config) · [SQL 实测](#verification) · [实施计划](#delivery)

## 1. 建议先确定的架构

用 Go 实现自托管的 BitTorrent 元数据索引器。ClickHouse 是唯一必需的远程数据服务。一个进程可以同时运行采集、写入、查询和 WebUI，也能把采集和查询拆到不同机器。只获取索引所需的元数据，不下载文件内容。

| 目标 | 设计决策 | 直接影响 |
|---|---|---|
| 减少跨机交互 | 默认在本地决定是否采集、补全或刷新，批次就绪后才借用数据库连接 | 热路径无逐条 SELECT。缓存未命中时允许重复获取 |
| 合并去重 | 经过校验的元数据按稳定身份写入 `ReplacingMergeTree`，活跃时间单独聚合 | 重放不降低文件完整度，未合并时搜索也要唯一 |
| 控制内存与延迟 | 缓存、队列和在途数据均有上限。每个写入流按 X 毫秒、N 个不同键、字节预算中最早到达者发送 | 低流量有延迟上界，高流量不必等待时钟 |
| 兼容多种出口 | 公网按用途选择出口，I2P 拥有独立身份，ClickHouse 固定走宿主机直连 | 代理失效时相应采集暂停，已有数据仍可写入和查询 |
| 降低运维成本 | 本地 WAL 记录待确认的写入和后续工作，分类结果与元数据分开 | 允许单机恢复和多实例重复采集，无需远程任务队列 |

**建议第一版交付顺序**　先验证存储语义及各出口最难的网络能力，再跑通从 DHT 到检索的最小闭环。HTTP、SOCKS5、WireGuard、Tailscale 和 I2P 均纳入交付范围。保留 bitmagnet 的导入、分类、搜索和运维思路，按阶段实现协议兼容。

<a id="upstream"></a>

## 2. 跟读 bitmagnet 后，哪些设计值得保留

下表中的链接固定到本次克隆的提交。运行时行为以实际创建组件和执行查询的代码为准。

| 路径 | 上游实际行为 | 对新项目的影响 |
|---|---|---|
| [启动组件](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/app/cmd/workercmd/command.go#L20-L61) · [爬虫入口](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/crawler.go#L61-L81) | 可按 worker 启动。发现节点、查找、抽样、分流、取 Peer、请求元数据、抓取活跃度、写入分别运行 | 保留分阶段并发，引入各阶段独立的限额和停机顺序 |
| [节点发现](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/discovered_nodes.go#L23-L62) · [响应器](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/protocol/dht/responder/responder.go#L51-L118) | 主动查找与入站 RPC 都能补充节点。`announce_peer` 校验令牌后写路由表的 Peer 集合 | 分开维护候选节点、短期 Peer 和已索引种子。能发包的出口未必能接收入站 RPC |
| [BEP 51 采样](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/sample_infohashes.go#L27-L78) · [通道参数](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/factory.go#L78-L125) | 抽样结果先经过内存 Stable Bloom Filter。对有新结果且间隔超过 300 秒的节点，上游把间隔改为 60 秒 | 本项目尊重 [BEP 51 返回的间隔](https://www.bittorrent.org/beps/bep_0051.html)。概率过滤器只可用于加速，误判不能永久丢弃未知种子 |
| [哈希分流](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/infohash_triage.go#L27-L104) · [屏蔽记录](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/blocking/manager.go#L92-L195) | 批内去重、过滤屏蔽项，再批量按哈希左连接种子与 DHT 来源。缺资料、过期、已完成走不同分支。屏蔽集合还涉及 PostgreSQL 大对象 | 本地索引记录完整度和刷新期限，精确屏蔽名单独立于近期去重缓存 |
| [获取 Peer](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/get_peers.go#L45-L88) · [元数据请求](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/request_meta_info.go#L29-L59) · [校验](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/protocol/metainfo/parse.go#L12-L23) | 先询问提供样本的节点，按 Peer 顺序尝试。使用原始 info 字节核对哈希后再解码 | 同一任务保留少量来自不同节点的候选 Peer，校验成功即取消其余尝试。失败仅短期冷却 |
| [写入元数据](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/persist.go#L36-L146) · [文件截断](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/persist.go#L150-L214) | 批内按哈希合并，事务内分别写种子、文件、来源、可选 pieces 和分类任务。文件超限保留前缀及真实总数 | 同一行存放经过校验的目录前缀。分类和统计独立更新，避免再次传输大字段 |
| [活跃度采样](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/scrape.go#L28-L70) · [来源更新](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/persist.go#L216-L283) | 元数据提交后再用 DHT `get_peers` 的 scrape 扩展估算做种和下载人数 | 显示估计值、采样时间和来源。重复发现不代表新增 Peer，也不等于人数已刷新 |
| [任务消费](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/queue/server/server.go#L157-L265) · [分类读取](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/processor/processor.go#L41-L82) · [分类保存](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/processor/persist.go#L53-L110) | 轮询队列，以 `FOR UPDATE SKIP LOCKED` 认领任务，回读文件、提示、来源和已有分类，再通过事务保存结果 | 不把行锁队列移植到 ClickHouse。首次分类直接消费本地摘要，离线重分类按主键分页 |
| [流式导入](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/importer/httpserver/httpserver.go#L49-L147) · [提示数据](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/importer/importer.go#L257-L295) | `POST /import` 逐行读取 JSON，可写入仅有名字、哈希、大小和分类提示的记录 | 允许先导入线索，保留来源和导入批号。未校验的记录不会覆盖正式元数据 |
| [分类工作流](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/classifier/classifier.core.yml#L1-L109) · [检索对象](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/database/search/search_torrent_content.go#L24-L88) · [Torznab](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/torznab/adapter/adapter.go#L21-L37) | 上游先判类别、解析属性及尝试关联内容。常用检索围绕 `torrent_content`，Torznab 使用相同查询服务并关闭总数查询 | 基础搜索直接读元数据，分类积压时新种子仍然可见。各 API 共用一套筛选及去重语义 |

### 2.1 容易从配置说明中漏掉的细节

- [默认配置](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/config.go#L27-L36) 的 `scaling_factor=10`，结合[通道构造函数](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/concurrency/buffered_concurrent_channel.go#L14-L25)，实际元数据并发上限为 400，输入缓冲为 100。两者含义不同。新项目按连接数与在途字节同时限流。
- [工厂代码](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/factory.go#L81-L121) 的哈希分流批次为 1,000 条或 20 秒，种子、来源各为 1,000 条或 60 秒。[批处理通道](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/concurrency/batching_channel.go#L42-L74) 计数的是原始输入，随后才在消费端去重。新项目先按键合并再计算 N。
- 上游配置给出的重新引导间隔是 1 分钟，工厂实际填入 10 分钟。新项目用假时钟检查最终生效的值，`config show` 同时输出来源并遮盖密钥。
- 上游默认保留前 100 个文件、关闭 pieces、30 天后重新估算活跃度。分类任务通常每 100 个哈希一组，延迟 1 分钟给 scrape 留时间。新设计允许人数稍后到达，无须推迟基础索引。

### 2.2 一次批量消费到底产生多少数据库操作

例如一次收到 1,000 个不同的有效种子，每个有 8 个保留文件，均来自 DHT，关闭 pieces，所有抓取成功。根据[持久化代码的切批大小](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/persist.go#L90-L131)，可推算上游约有 10 批种子、80 批文件、10 批来源、1 批分类任务，合计 **101 次批量 INSERT**。若随后 1,000 个 scrape 结果整批返回，还约有 10 次来源写入。这个推算未包括事务控制、查重、队列消费和分类回读，不能当作抓包测得的 RTT。

新方案在同样数据能装入一个批次的前提下，元数据流只从 Go 发起 **1 次主表 INSERT**。v1 映射由数据库内的物化视图生成。发现时间和人数分别跨批合并，各自满足阈值时再写。分类启用时另计。物化视图仍消耗服务器算力和存储，验收同时记录各表新增的 part 数量。

另一个直接影响带宽的例子是[仓库自带的 Ubuntu 测试种子](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/protocol/metainfo/read_torrent_file_test.go#L11-L40)。本次本地解析得到文件大小 376,676 字节，其中 `info` 占 376,419 字节，`pieces` 占 376,320 字节，约为整个样本的 99.91%。因此只在校验期间持有原始字节，默认不把 pieces 发给 ClickHouse。这个比例只代表该样本。代价是仅凭数据库记录无法还原完整的 .torrent 文件。

## 3. 采集、补全与重试

```mermaid
flowchart LR
    P["公网 DHT"] --> T["按网络和哈希分流"]
    I["I2P 独立节点"] --> T
    U["导入线索"] --> T
    T -->|未知或缺资料| M["获取并校验 info"]
    T -->|已知| A["本地合并发现时间"]
    T -->|采样过期| S["独立 scrape"]
    M --> W["本地 WAL 与分流批处理"]
    A --> W
    S --> W
    W -->|宿主机直连| C[("ClickHouse")]
    W --> R["本地分类与重试"]
    R -->|批量直连| C
    C --> Q["查询服务与 WebUI"]
```

### 3.1 先区分三种身份

1. **网络线索**。在完成校验之前，用 `(scope, hash_kind, digest)` 标识任务。`scope` 表示 `public` 或 `i2p`。DHT 返回的 20 字节值可能是 v1，也可能是截断的 v2。不能只凭长度认定是 v1。只有截断值且匹配有歧义时，保留候选，继续核验。
2. **已验证的种子**。对原始 bencode `info` 字节计算 SHA-256 作为内部 `torrent_id`，连同 scope 构成主键。v1 校验 SHA-1，v2 校验 SHA-256，具备完整目标哈希时必须逐字节匹配。仅有网络短值时先核对对应的 20 字节，再保存计算出的完整摘要及其来源。纯 v1 的内部 ID 不对外宣称为 v2。
3. **外部标识**。通过 [BEP 52](https://www.bittorrent.org/beps/bep_0052.html) 的结构与文件布局校验后，Hybrid 的 btih 与 btmh 指向同一条记录。v1 从别名表解析，v2 直接按完整 ID 和 `has_v2=1` 查主表。别名若对应多个候选则返回歧义，不能任取一个。公开网络和 I2P 的同一内容默认分两条记录，查询需明确网络范围。

上游 [protocol.ID](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/protocol/id.go#L51-L63) 固定为 20 字节。新项目将网络短值、完整哈希和内部 ID 定义为不同 Go 类型。元数据只验证 [BEP 9](https://www.bittorrent.org/beps/bep_0009.html) 所取得的 info 及其可检查的结构，不声称已验证文件内容或缺少的 v2 piece layers。

### 3.2 本地调度决策

| 本地状态 | 再次发现时的动作 | 退出条件 |
|---|---|---|
| 已屏蔽 | 丢弃，阻止旧任务重放后重新公开 | 明确解除屏蔽 |
| 等待、获取中、已校验待写 | 合并新来源，保留有限候选，不重复派发 | 成功确认、取消或进入失败冷却 |
| 只有导入提示 | 优先补全。来源、日期、标签保留在提示记录中 | 校验通过后关联正式 ID |
| 元数据已截断 | 保存的文件数量低于当前目标且预算允许时补全 | 达到目标，或记录触发的字节限制及策略版本 |
| 已知且完整 | 合并 first/last seen。到刷新期限才独立发起 scrape | 新一轮观察或缓存淘汰 |
| 暂时失败 | 区分无 Peer、超时、代理离线和校验错误。按原因退避 | 冷却结束，或收到可尝试的新 Peer |
| 未命中 | 默认直接获取。可选对一组冷键做一次批量查询 | 进入等待状态 |

- `known` 保存完成度、文件数、截断原因、最近采样和别名，精确 LRU 淘汰。可选将已确认状态持久化为本地索引，按数据库实例、库名及数据集版本隔离。清库或切换后失效，可从 ClickHouse 分段重建。
- `pending` 原子认领，容量用尽时停止派发，不能淘汰正在执行的任务。主表收到成功确认后才能进入 known。重启先从 WAL 重建未确认集合，再开放新采集。
- `failed` 只处理暂时性失败。单个 Peer 发来错误数据不能封禁整个哈希。代理离线归到出口故障，不消耗种子的重试额度。
- `activity` 按网络、正式 ID、来源合并时间。达到上限先封批或施加背压，不能像普通 LRU 一样丢弃未发送的数据。
- 多实例默认各自持有缓存，允许同时抓到同一条。跨实例去重由存储和查询完成。重复获取成本显著时再开启 `batch_lookup`，把一批待查键作为一张临时输入表联查，超时可继续采集。默认启动不拉取全库哈希。

### 3.3 获取和解析的资源边界

DHT 维护各自的 IPv4、IPv6 路由表，记录节点能力、下一次采样时间和最近成功时间。优先向返回样本的节点发起 `get_peers`，无结果时在预算内查询邻近节点。对单个目标、每个出口和全局分别限制请求速率与在途数量。过载先减慢新抽样，保留已建立连接的响应处理能力。

Peer 请求经过 [BEP 10](https://www.bittorrent.org/beps/bep_0010.html) 协商和 BEP 9 分片获取。校验声明大小、分片索引、尾片长度及重复分片，限制总字节、路径长度、文件数量和解析深度。重复的分片不增加完成计数。输入通过校验后再构造目录、过滤私有种子及应用屏蔽规则。发现 `private=1` 后默认停止公网传播和继续查找，明确授权的私有导入仅在本地展示。

<a id="storage"></a>

## 4. ClickHouse 数据模型

可运行的表结构、物化视图和断言见 [verify-mergetree.sql](./verify-mergetree.sql)。脚本覆盖下表前三项。其余项为后续模块设计。

| 表 | 引擎与排序键 | 写入与查询规则 |
|---|---|---|
| `torrent_meta` | `ReplacingMergeTree(retained)`，`(scope, torrent_id)` | 仅存已验证的不可变属性和确定顺序的文件前缀。列表只读需要的列 |
| `torrent_alias_v1` | `ReplacingMergeTree`，`(scope, v1_digest, torrent_id)` | 增量物化视图仅为有 v1 的记录写别名。查候选用 DISTINCT 或 FINAL |
| `torrent_seen` | `AggregatingMergeTree`，`(scope, torrent_id, source)` | `SimpleAggregateFunction(min/max, DateTime64)` 保留首末时间。查询也按同一键取 min、max |
| `torrent_health` | `ReplacingMergeTree(sample_revision)`，`(scope, torrent_id, source)` | 每次成功采样保存同一时点的完整估计值，保留未知和 0 的区别。失败不能抹掉上次成功结果 |
| `torrent_hints` | `ReplacingMergeTree(revision)`，`(scope, source, hash_kind, digest)` | 独立保存外部导入线索及批号。核验后关联正式记录 |
| `torrent_classification` | `ReplacingMergeTree(revision)`，`(scope, torrent_id, workflow)` | 分类、解析属性和规则版本组成完整快照。重新分类不改主表 |
| `torrent_overrides` | `ReplacingMergeTree(revision)`，`(scope, torrent_id)` | 显式标签、人工纠正及隐藏状态，由管理服务串行发布 |

**为什么用文件数量作为替换版本**　同一份已验证的原始 info 决定了名称、大小及完整文件顺序。固定解析规则下，若两次分别保存前 100 和前 500 项，应保留 500 项，与到达时间无关。`retained` 由 `length(files)` 自动生成。同一版本的内容必须完全一致，所有字符串规范化和文件排序规则必须固定。解析规则升级需要重建新版本表并切换。用户主动缩减历史保留范围也须另行处理，降低配置只影响新写入。

- 单文件按 1 条目录记录归一化。真实 `file_count`、`total_size` 按完整文件树计算，Hybrid 不重复计算两套布局或把对齐填充算作用户文件。`retained < file_count` 时界面显示“仅保留前 N 项”，文件搜索也应标明覆盖范围。
- 主表与别名表默认不按时间分区。ClickHouse [只在分区内合并](https://clickhouse.com/docs/partitions)，按发现月份分区会使跨月重复长期共存。未来分片必须按稳定键定位，别名反查需另测分片路由成本。
- [ReplacingMergeTree](https://clickhouse.com/docs/engines/table-engines/mergetree-family/replacingmergetree) 以完整排序键去重，合并时机不确定。任何业务计数和分页都不能依赖物理行数。生产不安排周期性 `OPTIMIZE FINAL`。
- [增量物化视图](https://clickhouse.com/docs/materialized-view/incremental-materialized-view) 处理新插入块，源表后台合并不替目标表撤回旧行。别名表能容忍重复。对于部分写入、迟建视图或修复后的重放，提供按 ID 区间从主表重建别名及差异核对的命令。物化视图与主表不能假设跨表原子提交。
- 其他快照表使用独立的业务版本。健康采样用采样时刻及写入者、序号消除并发冲突，重试复用原值。分类按规则代次及任务序号递增，旧代次晚到不能覆盖新结果。管理修改由单一写入者分配持久化序号。不同表不共享替换版本。
- [BEP 33](https://www.bittorrent.org/beps/bep_0033.html) 的人数来自概率估计，同次多节点采样可先合并相应位图再估算。跨次结果不相加。第一版保留最后一次有效估计，长期趋势单独规划。

### 4.1 合并前也要得到正确结果

按 ID 取详情时，可以使用 `FINAL` 并限定完整排序键。对一批候选使用 `argMax(tuple(...), retained)` 选择同一版本的整行。筛选“文件未补全”、分类、标签、屏蔽等会变化的值时，必须先选胜出版本再过滤，避免旧版本重新出现。不要把这些条件提前移入 PREWHERE。

标题、总大小等对同一 ID 不变的字段可先筛选。下面是按大小排序的最小查询，实际由驱动绑定参数。分页前先按种子归并，下一页用最后一行的大小和 ID 作游标。

```sql
SELECT torrent_id, any(name) AS title, max(total_size) AS bytes
FROM torrent_meta
WHERE scope = {scope:String} AND name_query LIKE {pattern:String}
GROUP BY torrent_id
ORDER BY bytes DESC, torrent_id ASC
LIMIT {page_plus_one:UInt32};
```

后续页可在 WHERE 追加 `total_size < last_size OR (total_size = last_size AND torrent_id > last_id)`，整体加括号。若按活跃度或类别筛选，先聚合所需的辅助表并在分页前关联。仅用来展示的附加字段可以在确定页内 ID 后一次批量读取。多页查询期间允许数据变动，不承诺跨请求快照。

<a id="batch"></a>

## 5. 远程写入、内存和断线恢复

### 5.1 明确 X、N 与缓存容量的含义

| 参数 | 建议起始值 | 生效规则 |
|---|---:|---|
| `cache.known_hash_capacity` | 1,000,000 | 已确认的哈希映射条目数，Hybrid 可能占多个键 |
| `cache.pending_hash_capacity` | 50,000 | 等待、在途和待确认任务总数上限，达到上限暂停新任务 |
| `cache.failed_hash_capacity` | 100,000 | 带过期时间的近期失败记录 |
| `cache.activity_capacity` | 200,000 | 尚未发出的活跃键上限 |
| `writer.flush_interval_ms` | 5,000 | 从当前非空批次第一个键进入开始计时，后续更新不能推迟它 |
| `writer.batch_size` | 10,000 | 当前流内不同排序键的数量，重复更新同一键仍只占 1 项 |
| `writer.max_batch_bytes` | 33,554,432 | 每批编码前估算的有效载荷预算。加入下一项将超限时先封批 |
| `writer.buffer_bytes` | 134,217,728 | 全部流活跃批、已封批、重试与发送中的共享缓冲预算 |
| `writer.activity` | 60,000 ms / 50,000 项 | 活跃时间单独合并。采样结果是另一个流，可继承默认值 |

X 和 N 采用 **或** 条件。每个目标表由一个聚合器先合并再封批，多个发送协程共用封好的批次，避免每个协程只收集到几个项目。无数据时不发送空包。X 约束的是等待封批时间，队列拥堵、网络和服务器确认耗时另计。单项超过预算时先按目录策略截断，仍无法容纳则隔离并计数。

**验收示例**　X=5,000、N=3。第 0 毫秒收到 A，第 100 毫秒又收到 A，第 200 毫秒收到 B。若第 300 毫秒收到 C，立即发送 A、B、C 三项。若 C 始终没有到达，第 5,000 毫秒发送 A、B 两项。相同键的替换沿用表的合并规则。

容量与内存需分开控制。100 万个 32 字节摘要仅原始数据就约 30.5 MiB，Go map、别名、状态和淘汰结构另计。即使只开 128 个请求，每个允许 16 MiB 也可能同时申请 2 GiB。解码前按预告大小申请共享配额，处理后立即归还，超预算推迟任务。使用堆剖析与 RSS 实测校准，配置中的字节预算不等于整个进程的内存上限。

### 5.2 降低网络往返和流量

1. 使用 [clickhouse-go/v2 Native API](https://clickhouse.com/docs/integrations/language-clients/go/clickhouse-api)，连接复用并启用 LZ4，带宽紧张时对比 ZSTD。默认由 Go 聚合、ClickHouse 同步确认。先填充本地批次，再 `PrepareBatch → Append → Send`，避免等待期间占用连接。批次在发送前按排序键排序。
2. 每批只对目标表发起一次 INSERT，禁止每行 Ping、查存在性或更新。驱动在 [prepareBatch 阶段](https://github.com/ClickHouse/clickhouse-go/blob/main/conn_batch.go) 已与服务端交互，故分别记录 SQL 条数、连接数、实际收发字节和耗时。迁移、健康检查、交互查询及补偿任务单独计量。
3. 假设持续收到每秒 2,000 个不同键，5 秒 10,000 个，字节预算充足时主表约每秒 0.2 次 INSERT。若每行平均 8 KiB，32 MiB 约能装 4,096 行，约 2.05 秒就封批。根据实际行宽及 [ClickHouse 批量建议](https://clickhouse.com/docs/best-practices/selecting-an-insert-strategy) 调整。过小的 X 会制造大量小 part，配置检查给出警告。
4. 大量重复键只更新内存中的最小和最大时间。各实例独立聚合，采用启动错峰。默认不为每个新种子回查分类结果，报表缓存按短周期刷新，空闲时没有任务队列轮询 SQL。

### 5.3 失败处理和一致性边界

默认启用本地 WAL。磁盘只保存归一化记录、业务版本、任务摘要和确认进度，按段回收。持久化索引可以删除重建，未确认的 WAL 不能随意删除。

| 事件 | 处理方式 |
|---|---|
| 元数据通过校验 | 以同一条本地日志记录主表写入、首次发现时间和待分类工作。分组同步到磁盘后才算本地已接收 |
| 主表成功，其他流仍待处理 | 分目标记录确认进度。主表可先展示，首次发现时间、别名修复与分类可独立追赶 |
| 服务器可能成功但 ACK 丢失 | 按原 ID、版本、时间和数据重放。允许相同记录多次到达，查询必须保持幂等 |
| 临时网络错误 | 指数退避加随机抖动，重试与新流量共享并发预算。断线期间不丢弃已持久化的任务 |
| 非法单行、鉴权错误、表结构不兼容 | 数据错误可拆批定位并隔离坏行。鉴权或结构错误暂停该流并告警，禁止持续拆分重试 |
| WAL 或 pending 达到上限 | 暂停新增采集和导入，继续排空积压。恢复到低水位后再放行。导入接口返回可重试状态及已确认位置 |
| 正常关机或崩溃重启 | 停止发现，等待在途任务，在截止时间内封批并同步剩余日志。重启时校验段及尾部记录，恢复未确认任务 |

候选节点和未校验的短期线索允许丢失。普通重复发现时间可先在内存聚合，到封批时写 WAL，异常退出最多损失当前未持久化的观察窗口。导入接口区分“本地持久化”和“ClickHouse 已确认”。本地磁盘损毁不在单机 WAL 的保证范围内。

<a id="network"></a>

## 6. 出口设计与 ClickHouse 隔离

上游的 [Compose 示例](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/docker-compose.yml#L1-L59) 让整个进程共享 Gluetun 网络。源码还直接调用 [net.ResolveUDPAddr](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/dhtcrawler/bootstrap.go#L11-L35)，[DHT 服务](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/protocol/dht/server/factory.go#L42-L69) 使用 IPv4 默认地址，[元数据拨号](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/protocol/metainfo/metainforequester/requester.go#L129-L160) 指定 `tcp4` 并断言为 `*net.TCPConn`。仅修改 HTTP 客户端会遗漏 DHT、DNS 和 Peer 连接，用户态连接也不一定支持 TCP 专有选项。

新项目在创建组件时注入四种能力，分别为流式拨号、数据报收发、名称解析和可选入站监听。每个出口报告能力与健康状态。公网 DHT 需要一个可向多个对端收发的 UDP 端点，单目标 UDP Dial 成功只能证明部分能力。公网可达的入站监听需另验，只有出站能力时明确标记为仅主动查询模式。

| 出口 | 计划能力 | 启动与验收条件 |
|---|---|---|
| Direct | 显式选择的宿主机 TCP、UDP 和 DNS | 仅在路由明确选择它时生效 |
| HTTP | [CONNECT](https://www.rfc-editor.org/rfc/rfc9110.html#name-connect) 承载 Peer TCP，HTTP 客户端走代理 | 确认代理允许目标端口。普通 HTTP 代理不能独立承载 UDP DHT，要求另配 DHT 出口或关闭该组件 |
| SOCKS5 | 用户名密码、域名目标、CONNECT 和 [UDP ASSOCIATE](https://www.rfc-editor.org/rfc/rfc1928.html) | 保持控制连接，验证中继的多目标回复及地址族。UDP 不可用时不启用该 DHT 路由 |
| WireGuard | [wireguard-go 用户态 netstack](https://pkg.go.dev/golang.zx2c4.com/wireguard/tun/netstack) 内独立收发 TCP、UDP、DNS | 读密钥、Peer、地址、AllowedIPs、DNS、MTU 和保活。不执行配置中的系统脚本或改宿主路由。验证双栈、MTU 与断线重连 |
| Tailscale | [tsnet 嵌入式节点](https://pkg.go.dev/tailscale.com/tsnet) 登录，持久化身份。列出已批准的 Exit Node，按名称、IP 或稳定 ID 选择 | 解析为唯一节点 ID，设置 ExitNodeID，确认实际出口。分别验证 TCP、UDP 多目标、DNS 与节点掉线。不能确认出口时停用对应任务 |
| I2P | 随部署运行独立 Java I2P Router，或连接已有 Router。应用保留独立 Destination，经 [SAM](https://i2p.net/en/docs/api/samv3/) 访问网络 | 先验证长会话、I2P Tracker 和 Peer，再验 SAM 3.3 主会话与子会话共用身份的 I2P DHT。不能仅凭 SAM 连接成功宣称节点可工作 |

**Tailscale 登录流程**　首次用 Auth Key 或交互式登录链接，后续复用私有状态目录。提供 `network tailscale login`、`network tailscale exits`、`network check`。所选节点撤销授权、重名或离线时暂停连接，清空相关连接池。若 tsnet 的数据报能力无法满足 DHT，验证在独立网络命名空间中运行 Tailscale 辅助进程，仅让采集模块接入。该备选路径也必须通过同样的隔离测试。

**DNS 与控制连接**　入口代理服务器、WireGuard 对端及 Tailscale 自身的建链和认证流量，与采集目标流量分开记录。采集目标的域名解析必须跟随对应出口。SOCKS5 转交域名适用于可传域名的请求，DHT 引导若需要 IP，则在隧道内显式查询 DNS。tsnet 默认解析存在宿主机回退路径，严格模式使用经所选出口访问的专用解析器，缺少该能力时拒绝启动对应路由。出口异常不自动切换到直连。

**I2P 的边界**　按 [I2P BitTorrent 规范](https://i2p.net/en/docs/applications/bittorrent/) 单独处理 Destination、节点标识、Tracker、PEX 和 DHT。I2P 与公网不共享 Peer、节点、冷却状态或对外查询，不把 I2P 发现的哈希自动送到公网补全。默认关闭 I2P 的外部分类 API。完整 Router 由配套进程承担，Go 程序负责会话和索引协议。仅支持流式会话的 Router 明示能力缺失。

### 6.1 数据库直连是不可覆盖的约束

- `storage/clickhouse` 只接收数据库地址、TLS、凭据、超时、连接池和可选本地源地址。其构造函数不接受采集出口。`network.routes.clickhouse` 属于非法配置。读写、迁移、健康检查、重放和后台修复全部使用相同的直连规则。
- 使用 Native TCP，单独使用宿主解析器与拨号器。即使设置了 `HTTP_PROXY`、`HTTPS_PROXY` 或 `ALL_PROXY`，也不能将数据库连接发往代理。远程数据库建议启用 TLS 并验证主机名及 CA。
- [clickhouse-go 的连接实现](https://github.com/ClickHouse/clickhouse-go/blob/main/conn.go) 优先使用自定义 `DialContext`。需要绑定源地址时，启用 TLS 的自定义拨号器必须自己完成 TLS 握手与证书验证。锁定驱动版本后再做证书错误测试。
- 应用直连仍遵循宿主机路由。如果宿主已有全局 VPN 或透明代理，需要单独为数据库设置直达路由。验收查看服务端来源地址、代理记录和路由，不单凭请求成功判断。

<a id="config"></a>

## 7. 配置草案

以下数值是压测起点。命令行显式参数优先，其次是环境变量、`config.yml`、内置值。沿用上游[环境变量映射](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/config/configresolver/envresolver.go#L17-L37)的路径形式，新增 `MH_` 前缀。示例中公网 DHT 经 WireGuard，元数据经 SOCKS5，外部 HTTP 经 HTTP 代理。Tailscale 和 I2P 作为可选配置展示，未选中时不初始化。

```yaml
server:
  listen: "127.0.0.1:8080"
clickhouse:
  address: "ch.example.net:9440"
  database: magnet
  username: indexer
  password: "${CLICKHOUSE_PASSWORD}"
  tls: true
  compression: lz4
  max_open_connections: 8
  max_idle_connections: 4
  dial_timeout_ms: 5000
cache:
  known_hash_capacity: 1000000
  pending_hash_capacity: 50000
  failed_hash_capacity: 100000
  failed_hash_ttl_seconds: 3600
  activity_capacity: 200000
  persistent: true
  batch_lookup: false
writer:
  batch_size: 10000
  flush_interval_ms: 5000
  max_batch_bytes: 33554432
  buffer_bytes: 134217728
  workers: 2
  activity:
    batch_size: 50000
    flush_interval_ms: 60000
  wal:
    directory: ./data/wal
    max_size_mb: 4096
    retry_interval_ms: 5000
    max_retry_interval_ms: 300000
crawler:
  enabled: true
  ipv4: true
  ipv6: false
  bep51: true
  metadata_workers: 128
  metadata_timeout_ms: 15000
  max_metadata_bytes: 16777216
  metadata_inflight_bytes: 134217728
  save_files_threshold: 100
  rescrape_interval_hours: 720
network:
  routes:
    dht: wg
    metadata: socks
    http: proxy
    tracker_udp: wg
  transports:
    wg:
      type: wireguard
      config_file: ./secrets/wg0.conf
    socks:
      type: socks5
      url: "socks5://127.0.0.1:1080"
      username: "indexer"
      password: "${SOCKS_PASSWORD}"
      remote_dns: true
    proxy:
      type: http
      url: "http://127.0.0.1:7890"
    tail:
      type: tailscale
      hostname: magnet-harvester
      state_dir: ./data/tailscale
      exit_node: my-exit-node
i2p:
  enabled: false
  router:
    mode: managed
    implementation: java-i2p
  sam:
    address: "127.0.0.1:7656"
  identity_file: ./data/i2p/destination.key
  dht:
    enabled: true
metrics:
  listen: "127.0.0.1:9090"
```

例如只调整缓存、发送条件并改用 Tailscale 抓取 Peer 元数据，可以覆盖以下值。静态字段用路径转大写并用下划线连接。出口名称限定为小写字母和数字，避免动态名称映射冲突。

```dotenv
MH_CACHE_KNOWN_HASH_CAPACITY=2000000
MH_CACHE_PENDING_HASH_CAPACITY=100000
MH_WRITER_FLUSH_INTERVAL_MS=10000
MH_WRITER_BATCH_SIZE=20000
MH_WRITER_ACTIVITY_FLUSH_INTERVAL_MS=90000
MH_NETWORK_ROUTES_METADATA=tail
MH_NETWORK_TRANSPORTS_TAIL_EXIT_NODE=my-exit-node
MH_NETWORK_TRANSPORTS_TAIL_AUTH_KEY=<secret>
```

配置校验拒绝未知键、重复出口名、缺少引用的出口、非正数阈值、无法容纳一个批次的缓冲区和不支持的协议组合。只解析已启用出口所需的密钥，未设置登录密钥时可显式进入交互登录。`config check` 不拨号，`network check` 单独测试可达性。密钥、登录 URL、I2P 身份文件和带凭据的代理地址不能进入常规日志或监控标签。

## 8. 搜索、分类和产品功能

### 8.1 让索引先可用

- **导入**。支持 .torrent、磁力链接和 [bitmagnet 的逐行 JSON 入口](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/importer/httpserver/httpserver.go#L49-L112)。仅提供哈希的记录在“待补全”中可查，提示与可信元数据分别展示。以每行结果、失败原因和批号支持断点重试，未确认的条目不计入成功数。
- **分类**。先从完整文件树提取扩展名、大小分布、名称和语言等摘要，再进行目录截断。第一版用本地规则分类，后续加入可版本化的工作流和可选 TMDB 增强。外部请求走指定 HTTP 出口。手动标签及分类提示优先级明确，自动重跑不能覆盖用户修改。
- **重分类**。参考[上游按哈希游标遍历的实现](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/processor/batch/queue/handler.go#L74-L126)，按范围读取缺失或过期的分类，成功后存断点。规则需要历史上未保留的文件时标记待补全。任务键包含网络、ID 与工作流代次，旧任务重放不会覆盖新结果。
- **屏蔽和删除**。对照[上游 GraphQL 变更接口](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/graphql/schema/mutation.graphqls#L1-L17)，先持久化精确屏蔽记录，查询、重试和重分类都应用它，失效搜索缓存。物理清理由低频批处理完成，管理界面区分已隐藏与已清除。多实例等到各服务确认策略版本后再报告全局生效。

### 8.2 查询、API 和 WebUI

| 功能 | 首个可用版本 | 后续验收 |
|---|---|---|
| 名称搜索 | 大小写归一化、中文子串、多词 AND、引号短语、大小过滤和稳定游标 | 对照[上游搜索语法](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/bitmagnet.io/guides/text-search.md#L13-L49)验证 OR、排除、前缀、括号和繁简体。未支持的语法明确提示 |
| 详情与文件 | 两种完整哈希查找、文件树、保留范围、磁力链接、来源和发现时间 | 文件名检索、扩展名筛选、按来源的活跃估计 |
| API | REST 统一查询模型，详情与列表均按 scope 授权。默认多取一行判断下一页 | GraphQL 映射 [query schema](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/graphql/schema/query.graphqls#L1-L38)、标签和重处理。兼容程度逐项测试 |
| Torznab | 先实现 caps、search、分类、分页及有效磁力链接 | 按[上游映射](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/torznab/adapter/search_options.go#L14-L206)补电影、剧集季集号、音乐、书籍、IMDb/TMDB。caps 只声明已实现能力 |
| WebUI | Vue 3 + TypeScript，以 Go embed 分发。搜索、详情、运行状态、积压量 | 参考[上游仪表盘路由](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/webui/src/app/app.routes.ts#L30-L86)增加重试、分类任务、网络检测及重处理管理 |

[上游分词器](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/database/fts/tokenizer.go#L37-L90) 会处理音译与无空格语言。[查询层](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/database/query/query.go#L600-L652) 使用 PostgreSQL 全文检索及排名。ClickHouse 首先验证对统一规范化后的名称使用二元 n-gram 文本索引，再用 LIKE 匹配原有顺序。关键词中的 `%`、`_` 和转义符按字面量处理，单字检索单独限时。分词索引不能自动提供音译、繁简转换和相同相关度排名，需要建立中英文对照测试集。先测写放大和索引空间，再决定是否为文件路径建独立索引。

查询总数和分类分面按需计算，标明估算值。初始目标为普通列表一条 SQL，带展示信息至多再批量读取一次。按字段展开的 GraphQL 请求必须合并批量加载。缓存键包含网络、权限、过滤条件、策略版本与分页位置。默认只监听回环地址，对外服务启用鉴权，管理操作与只读查询分离。

<a id="verification"></a>

## 9. 已完成的验证与复现方法

本次对上游进行静态源码跟读，另外在 Docker 内使用 **ClickHouse Local 26.3.77.6** 验证了第 4 节的三张表。测试使用无网络、无挂载、2 个 CPU 和 2 GiB 内存的临时容器，镜像为 `clickhouse/clickhouse-server:26.3-alpine`，本次镜像摘要为 `sha256:b2bb44184efbe5ccdbbf829df6d10d0a1c2a82b437da1ead8d54a94faa751c06`。

先暂停三张表的后台合并。依次写入 A 的目录前缀、完整目录、迟到的前缀和重放的完整目录，再写入纯 v1、纯 v2 以及另一网络的 A。另有三次跨年、乱序及重复的时间观测。使用合成标识，不涉及真实网络采集。

| 断言 | 合并前 | 测试强制合并后 |
|---|---:|---:|
| 元数据物理行数 | 7 | 4 |
| 含网络范围的逻辑记录数 | 4 | 4 |
| 公网具有 v2 标识的记录数 | 2 | 2 |
| 全部 v1 别名逻辑行数 | 3 | 3 |
| 公网 A 经 v1 别名匹配到同一 ID 的记录数 | 1 | 1 |
| A 最佳目录中的文件数 | 2 | 2 |
| 公网错误显示为未补全的记录数 | 0 | 0 |
| 搜索“测试”后首两项的不同种子数 | 2 | 2 |
| 活跃时间物理行数 | 3 | 1 |
| 首次和最后发现日期，UTC | 2025-12-31 至 2026-01-03 | 同左 |

`EXPLAIN indexes = 1` 显示 `idx_name` 使用了“测试”这个二元词元。该结果证明查询计划识别了索引，小样本不足以判断生产环境的提速和磁盘成本。

在文档所在目录用 PowerShell 7 复现。脚本仅供临时库使用，包含控制合并和测试用的强制合并语句。

```powershell
$image = 'clickhouse/clickhouse-server@sha256:b2bb44184efbe5ccdbbf829df6d10d0a1c2a82b437da1ead8d54a94faa751c06'
Get-Content -LiteralPath ./verify-mergetree.sql -Raw -Encoding UTF8 |
  docker run --rm -i --network none --cpus=2 --memory=2g --entrypoint clickhouse $image local --path /tmp/mh-check --multiquery
if ($LASTEXITCODE -ne 0) { throw 'ClickHouse 验证失败' }
```

脚本使用 `throwIf` 断言。上述结果不覆盖远程 Native 传输、Go 驱动、真实 DHT、各代理、I2P、Tailscale 或规模压测。未启动上游全套服务，也未运行上游 Go 测试。

<a id="delivery"></a>

## 10. 落地顺序与验收

| 阶段 | 交付内容 | 通过条件 |
|---|---|---|
| P0　验证技术可行性 | 将上述 SQL 纳入自动验证。编写 Tailscale UDP、WireGuard、SOCKS5、I2P SAM 和数据库分流的最小实验 | SQL 已在本地通过。网络实验需记录实际源地址、回包和掉线结果，明确支持主动查询还是完整入站 |
| P1　写入与恢复 | Go 配置解析、建表迁移、本地精确缓存、有界批处理、WAL 和离线导入 | 假时钟覆盖 X、N、字节阈值、退出刷新。故障注入覆盖写入前、写后未确认、部分成功、磁盘满和重启 |
| P2　基本采集与查询 | 路由表、BEP 5/51、BEP 9/10、v1/v2/Hybrid 校验、BEP 33、REST 搜索与详情 | 受控 Peer 和种子样本覆盖校验失败、截断补全、重放、私有种子处理和跨页无重复。禁用分类也能查到元数据 |
| P3　公网出口 | Direct、HTTP、SOCKS5、WireGuard、Tailscale 登录、出口选择和掉线保护 | 逐出口测试 DNS、TCP、UDP、IPv4/IPv6 和重连。数据库在代理开启、关闭及中断时均走直连 |
| P4　I2P 节点 | 受管与外接 Router、持久身份、独立 Peer、Tracker、PEX 与 DHT | 重启复用身份。能通过真实会话获取受控元数据，独立验证 DHT 收发，公网侧无 I2P 查询 |
| P5　检索与管理 | 分类、导入兼容、WebUI、Torznab、GraphQL、屏蔽、标签和重处理 | 对照上游样本验证查询、过滤、分页、XML 与分类重放。无逐条回表，限权查询无跨网络混合 |
| P6　上线准备 | 单文件、镜像、Compose、迁移与恢复说明、可观测性及压测报告 | 24 小时稳定性、实际带宽、积压恢复、内存及 ClickHouse 合并压力达标后给出推荐配置 |

### 10.1 对远程 ClickHouse 的专门验收

1. **模拟采集**。固定数据集，对照 0%、50%、95% 三种重复率，分别测试短目录、长目录与大批导入。对照本地决策和可选批量查重，比较节省的数据库流量与额外的 Peer 获取量。
2. **网络成本**。在 0、50、100、200 ms RTT 下记录每万条有效元数据的 SELECT、INSERT、实际传输字节、连接重建次数、确认延迟 p50/p95/p99。固定输入 10,000 个不同键且未触发其他阈值时，预期主表 1 次 INSERT、采集查重 0 次 SELECT。
3. **隔离**。让 HTTP、SOCKS5 和隧道指向可观测测试出口，设置全局代理环境变量，分别执行迁移、批量写入、检索、健康检查和 WAL 重放。要求代理端无数据库连接，ClickHouse 看到预期直连地址。出口离线后禁止目标流量经宿主机回落。错误 TLS 证书必须被拒绝。
4. **可恢复性**。断开数据库直到触发背压，恢复后验证本地已确认记录无遗失、重复记录逻辑唯一、分类任务可继续、别名可修复。重试相同数据不应增加逻辑种子数或改变首次发现时间。
5. **容量**。从 100 万逐步扩大到 1,000 万和 1 亿逻辑记录。对比启用与关闭文本索引时的写入吞吐、查询延迟、扫描字节、压缩率、活动 part 数、合并积压、Go 堆与 RSS。记录机器和配置后再定延迟与内存目标。

**建议保留的运行指标**　每阶段输入和丢弃原因、缓存命中与淘汰、在途字节、各出口最后成功应答、按时间/数量/字节触发的批次数、实际每批行数、WAL 最老未确认时间、重放次数和分类延迟。进程存活、数据库可写、各出口可用分别报告。指标标签限定为阶段、流、出口与结果，禁止使用哈希或 Peer 地址作为标签。

### 10.2 建议代码边界

`cmd/magnet-harvester` 只负责命令和生命周期。`internal/network` 管理采集出口，`internal/crawler` 管理公网协议与任务，`internal/i2p` 管理独立会话，`internal/ingest` 统一导入和采集后的校验与归一化，`internal/writer` 管理聚合和 WAL。`internal/storage/clickhouse` 只依赖宿主网络与数据库配置。`internal/search`、`internal/classifier` 与 `internal/api` 共用领域模型。增加依赖测试，防止存储包间接引入采集代理。

建议新建独立 Go 模块，保留上游仓库作为只读研究基线。受管 I2P Router 由部署包提供。实现阶段若直接复用上游代码，按其 [MIT 许可证](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/LICENSE#L1-L21)保留声明，并核对第三方组件的许可证。
