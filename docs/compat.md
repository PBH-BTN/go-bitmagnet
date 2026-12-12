# Torznab 与 GraphQL 客户端兼容性

本文以 [bitmagnet e31b30d](https://github.com/bitmagnet-io/bitmagnet/tree/e31b30d7351c269dc801876f92ebc59d31fee545) 的客户端查询和 Torznab 适配器为参照。默认服务地址为 `http://127.0.0.1:8080`。在其他主机或容器中运行的客户端需要填写其可访问的地址。

## 为 Servarr 配置索引器

在 Sonarr、Radarr 等应用中添加自定义 Torznab 索引器，URL 填 `http://127.0.0.1:8080/torznab`，API Path 填 `/api`，API Key 推荐使用 `server.reader_token`。若客户端只接受完整端点，填写 `/torznab/api`。两个路径都可直接查询。优先用只读令牌，注意代理访问日志可能记录 URL 内的 `apikey`。

```sh
curl -G 'http://127.0.0.1:8080/torznab/api' \
  -H "X-API-Key: $READER_TOKEN" \
  --data-urlencode 't=tvsearch' --data-urlencode 'q=Example' \
  --data-urlencode 'season=2' --data-urlencode 'ep=6' --data-urlencode 'cat=5040,5045'
```

用 `t=caps` 查看模式和分类。`mode: full` 支持以下查询。

| `t` | 筛选与分类 |
| --- | --- |
| `search` | 通用查询，可用 `q` 和 `cat`。支持 PC 4000、游戏 4050、成人 6000 和 6070、其他 8000 及图片 100001。 |
| `movie` | 电影 2000。SD 2030、HD 2040、UHD 2045、3D 2060。3D 根据名称中的独立标记 `3D`、`3DSBS` 和 `3DOU` 识别。可用 `imdbid`、`tmdbid`、`year`。 |
| `tvsearch` | 剧集 5000。SD 5030、HD 5040、UHD 5045。可用 `imdbid`、`tmdbid`、`season`、`ep` 或 `episode`。 |
| `music`、`audio` | 音频 3000。未传 `q` 时用 `artist` 和 `album` 组成搜索词。 |
| `book` | 书籍 7000。电子书 7020、漫画 7030、有声书 3030。未传 `q` 时用 `author` 和 `title` 组成搜索词。 |

- 分类以逗号分隔或重复传递。多类取并集，再与查询类型和其他条件取交集。混合 `2030,5045` 只选择 SD 电影或 UHD 剧集。HD 包含 720、1080 和 1440，UHD 包含 2160 和 4320。单独请求不支持的分类会返回错误。
- IMDb ID 可带 `tt` 前缀，保留前导零。TMDB ID、季、集须为正整数。季 0、日期型集数、TVDB 和 TVMaze 标识查询未实现。标识查询依赖已保存的元数据，搜索过程中不会联网补全。
- 默认每页 25 条，`limit` 最大 100，`offset` 从 0 开始且不超过 100000。RSS 只返回 `public` 范围的公开可见条目。磁力链接支持 v1、v2 与混合哈希。来源未知的做种数留空，已知的零按 0 返回。
- `torznab:response` 的 `total` 是分页下界。有后续结果时为偏移量加本页条数再加 1，避免额外计数。错误码 100 表示令牌不正确，201 表示无效参数，202 表示不支持的操作，900 表示索引暂时不可用。
- `mode: basic` 仅通告通用搜索。使用 `t=search&q=...`，不要传入媒体标识、分类或季集。该模式不提供时间、来源或活跃度信息。

## GraphQL

向 `POST /graphql` 发送 JSON，支持 `query`、`variables`、`operationName`，使用 `Authorization: Bearer <token>` 或 `X-API-Key` 鉴权。只读账号可以查询可见条目。管理操作需要管理员，未配置鉴权的实例只适合受信任的本地环境。

```graphql
query Catalog($input: TorrentContentSearchQueryInput!) {
  torrentContent {
    page: search(input: $input) {
      totalCount
      hasNextPage
      items {
        infoHash
        title
        contentType
        episodes { label seasons { season episodes } }
        torrent { name size seeders leechers tagNames magnetUri }
        content { releaseYear overview externalLinks { url } }
      }
      aggregations { videoResolution { value label count } }
    }
  }
}
```

对应的 `variables` 可写为

```json
{
  "input": {
    "queryString": "Example",
    "page": 1,
    "limit": 20,
    "orderBy": [{ "field": "seeders", "descending": true }],
    "facets": {
      "contentType": { "filter": ["tv_show"] },
      "videoResolution": { "aggregate": true, "filter": ["V1080p", "V2160p"] },
      "torrentTag": { "logic": "and", "filter": ["demo", "archive"] }
    }
  }
}
```

- 支持别名、命名片段和内联片段。`scope` 默认为 `public`，可指定 `i2p`。私有和 I2P 条目不生成磁力链接。`infoHashes` 支持 1 至 100 个十六进制哈希，兼容 40 位与 64 位。为保留完整的 UInt64 范围，`size` 返回十进制字符串。
- `page` 从 1 起算，额外的 `offset` 会累加到分页偏移。仅支持一个 `orderBy`，字段可为 `published_at`、`updated_at`、`size`、`files_count`、`seeders`、`leechers`、`name`、`info_hash` 或 `relevance`。`relevance` 按最近发现排序，`info_hash` 按索引 ID 排序。
- 支持分面 `contentType`、`torrentSource`、`torrentTag`、`torrentFileType`、`language`、`genre`、`releaseYear`、`videoResolution`、`videoSource` 和 `videoCodec`。同类值默认取并集，来源、标签和题材可用 `logic: and`。文件类型按主分类统计。视频枚举示例包括 `V1080p`、`WEBDL`、`x265`。
- 字段选择决定查询开销。请求 `totalCount` 或 `aggregations` 时，完整模式增加一次合并聚合，每类最多 100 项。选择内嵌 `torrent.files` 时批量读取保留的目录，一次搜索最多返回 10000 个内嵌文件。`torrent.files(input: ...)` 也可按哈希单独分页，`totalCount` 只统计保留的文件。`torrent.listSources` 与 `torrent.suggestTags` 使用分面高频值，标签前缀与排除项在该范围内生效。同次请求中完全相同的数据库查询会复用结果，缓存不会跨用户或请求共享。
- `cached` 和 `aggregationBudget` 为兼容输入保留。单次请求限制为 32 KiB、4 个检索操作、1 个写操作，展开片段后至多 512 个选择项和 24 层。大量重复选择目录和统计桶字段也会触发查询开销限制。检查 HTTP 200 响应中的 `errors`。
- `basic` 模式仅提供名称、哈希、大小、范围和由此生成的链接。可按名称和大小排序，其他排序使用哈希顺序。媒体字段为空，标签、目录和管理操作不可用。

### 标签、重新分类与删除

```graphql
mutation Label($infoHashes: [Hash20!]!, $tagNames: [String!]!) {
  torrent { putTags(infoHashes: $infoHashes, tagNames: $tagNames) }
}
```

`putTags` 追加标签，`setTags` 替换全部标签（空数组清空），`deleteTags` 仅删除指定标签。`torrent.reprocess(input: ...)` 对 `infoHashes` 指定的记录重新分类，支持 `classifierWorkflow`、`classifierRematch`、`apisDisabled` 和 `localSearchDisabled`。所有种子写操作都需要管理员权限和明确的目标哈希，缺失或有歧义时整批拒绝。成功时返回 `null`。评分、片长等未存储字段返回空值。

**`torrent.delete(infoHashes: ...)` 会物理删除指定范围内的可见种子及其相关数据。** 未传 `scope` 时操作公网范围。删除后可能再次采集，如需持续排除请使用屏蔽功能。

### 任务队列与指标

完整模式的管理员可以查询和维护本机 `process_torrent_batch` 队列。`basic` 模式不开放队列、重新分类、物理删除或历史统计。下例只查询任务。

```graphql
query Queue {
  queue {
    jobs(input: {
      limit: 20
      orderBy: [{field: ran_at, descending: true}, {field: created_at, descending: true}]
      facets: {status: {filter: [pending, retry]}}
    }) {
      totalCount
      items { id queue status retries maxRetries runAfter ranAt processed running }
      aggregations { status { value count } }
    }
  }
}
```

- `queue.jobs` 默认每页 10 个，最多 100 个。`queues`、`statuses` 分别与 `facets.queue.filter`、`facets.status.filter` 取交集。支持按 `created_at`、`ran_at`、`priority` 依次排序。状态包括 `pending`、`retry`、`failed` 和 `processed`。
- `queue.enqueueReprocessTorrentsBatch(input: ...)` 接受重新分类参数及 `scope`、`contentTypes`、`orphans`、`batchSize`、`chunkSize`、`purge`。`contentTypes` 中的 JSON `null` 表示未分类。每批 1 至 500 条，默认 100。每轮 1 至 1000000 条，默认 10000。`purge: true` 会在入队前清理其他未运行任务及历史记录。
- `queue.purgeJobs(input: ...)` 按 `queues` 和 `statuses` 清理任务，跳过正在运行的任务。**显式传入空对象 `{}` 会清空所有可清理的任务**，包括历史记录。空列表和缺失的筛选变量会被拒绝。
- `queue.metrics` 仅管理员可用，返回队列各状态的创建时间桶、运行时间桶、任务数和 ISO 8601 格式的累计延迟。`torrent.metrics` 允许只读账号访问，按范围及 `sources` 汇总可见种子的最近观测时间。每个种子与来源组合只计一次，首次和末次观测相隔超过一小时记为 `updated: true`。
- 指标输入中 `bucketDuration` 可选 `minute`、`hour` 或 `day`，`startTime` 与 `endTime` 使用 RFC 3339，统一按 UTC 聚合。未指定时间时默认查询最近 24 小时，每个请求至多跨越 5000 个时间间隔。

### 复现上游查询测试

常规测试不依赖上游仓库。额外兼容测试从本地 checkout 读取上游全部 15 个 GraphQL 操作与所需片段，使用内存目录和临时 bbolt 队列。无需连接线上服务或 ClickHouse。

```powershell
$env:MH_BITMAGNET_GRAPHQL = (Resolve-Path ..\bitmagnet\graphql).Path
go test -count=1 ./internal/httpapi -run 'TestGraphQL|TestTorznab|TestXML'
```

另可将 `MH_TEST_CH_ADDRESS` 和 `MH_TEST_CH_PASSWORD` 指向一次性 ClickHouse 实例，单独运行 `go test -count=1 ./internal/httpapi -run TestGraphQLTorznabClickHouse`。测试使用原生协议，以默认用户创建和移除专用临时数据库，覆盖 full 和 basic 两种模式、管理员标签写入、只读账号权限、分面筛选、队列执行、历史指标、屏蔽和跨网络隔离删除。
