# HTTP API 与 WebUI

默认访问 [http://127.0.0.1:8080/](http://127.0.0.1:8080/)。WebUI 内嵌在 Go 程序中，浏览器只访问同源资源。可在“种子索引”按公网或 I2P 查询、查看详情和导入，在“运行状态”查看队列、出口及最近写入。运行状态每 5 秒刷新，索引列表按需查询。

队列、统计、永久删除和直接收录见[运行与管理](operations.md)。

## 认证与探针

启用鉴权后使用账号会话、`Authorization: Bearer <token>` 或 `X-API-Key`。仅 Torznab 接受 `apikey` 查询参数。详见[登录与权限](access.md)和[控制台使用说明](ui.md)。

| 路径 | 认证 | 语义 |
|---|---|---|
| `GET /`、`GET /assets/...` | 无 | 应用页面和静态资源，名单见 `/assets/licenses.txt` |
| `GET /healthz` | 无 | HTTP 服务可应答时返回 200 |
| `GET /readyz` | 无 | 最近数据库检查成功返回 200，失败返回 503 |
| `GET /api/session` | 无 | 当前角色、登录方式和索引模式 |
| `POST /api/session`、`DELETE /api/session` | 密码登录或当前会话 | 登录与注销 |
| `GET /metrics` | 任一角色 | Prometheus 文本格式，指标前缀 `magnetharvester_` |
| `GET /api/status` | 任一角色 | 本进程的发现量、命中量、累积写入量、缓冲、WAL 字节数、最近写入时间和路由配置 |

配置 `metrics.listen` 可另开只提供探针和 Prometheus 的监听地址。`crawler_enabled`、`i2p_enabled` 表示配置状态，不保证节点当前可达。`written` 统计成功写入的种子行，排除发现时间、导入线索和活跃度采样。重放时同一种子可重复计入。`batches` 统计所有写入流的成功批次。

以下示例使用 PowerShell 7，假设调用端也从 `MH_SERVER_TOKEN` 读取令牌。

```powershell
$base = 'http://127.0.0.1:8080'
$headers = @{}
if ($env:MH_SERVER_TOKEN) {
    $headers.Authorization = "Bearer $env:MH_SERVER_TOKEN"
}
Invoke-RestMethod "$base/api/status" -Headers $headers
```

## 查询与详情

`GET /api/search` 返回 `items` 数组和 `has_more`。列表不加载完整文件路径。每次请求只查一个网络。查询键按 UTF-8 编码。

| 参数 | 规则 |
|---|---|
| `scope` | `public`（默认）或 `i2p` |
| `q` | 名称关键词、双引号短语、排除词（如 `-beta`）、40 位十六进制 v1、64 位内部 ID 或完整 v2。最多 1024 字节 |
| `category` | `video`、`audio`、`book`、`software`、`image`、`other`，省略时全部分类 |
| `content_type`、`source`、`tag`、`language`、`genre`、`resolution`、`codec`、`imdb_id`、`video_source` | 与 category 一样支持逗号分隔多选，同一维度满足其中一项即可。`tag_all=true` 要求同时具备所选标签 |
| `year`、`season`、`episode`、`tmdb_id`、`min_seeders` | 非负整数 |
| `facets`、`files` | `facets=true` 获取总数和分面统计。`files=true` 同时检索已保存的文件路径 |
| `visibility` | `visible`（默认）。管理员还可使用 `hidden`、`blocked`、`all` |
| `sort` | `latest`（默认）、`oldest`、`size_desc`、`size_asc`、`name`、`seeders`、`leechers`、`files_desc` |
| `min_size`、`max_size` | 字节数，包含边界。省略或使用 0 表示不设相应限制 |
| `limit`、`offset` | 默认 25 和 0，分别允许 1–100 和 0–100000。跨页期间数据可能变化 |

`GET /api/torrents/{hash}?scope=public` 返回单条元数据，含 `files`、`file_count`、`source`、`first_seen`、`last_seen` 等。`id` 是内部标识，磁力链接应使用独立的 `v1` 和 `v2` 字段。缺少 `seeders` 或 `leechers` 表示未知。文件数超过保留阈值时，文件列表仅含已保存前缀。

```powershell
$page = Invoke-RestMethod "$base/api/search?scope=public&q=ubuntu&limit=10&sort=size_desc" -Headers $headers
if ($page.items.Count) {
    $id = $page.items[0].id
    Invoke-RestMethod "$base/api/torrents/$id" -Headers $headers
}
```

基本模式只返回 `scope`、`id`（哈希别名）、`v1`、`v2`、`name` 和 `total_size`。支持名称、哈希、大小和分页，按名称或大小排序，不记录时间。使用只适用于完整模式的分类条件会得到空结果。

常见错误为 400 参数无效、401 未登录或令牌无效、403 权限不足、404 查无详情、503 查询服务暂不可用。JSON 错误包含 `error`。

## 批量管理与导出

完整模式下管理员可向 `POST /api/manage` 提交 JSON。`ids` 取自搜索结果的 64 位十六进制 `id`，一次最多 100 条。成功返回 `updated`。以下操作把本次查询返回的记录打上标签。

```powershell
$body = @{scope='public'; ids=@($page.items.id); action='add_tags'; tags=@('Linux')} | ConvertTo-Json -Compress
Invoke-RestMethod "$base/api/manage" -Method Post -Headers $headers -ContentType 'application/json' -Body $body
```

- `add_tags`、`remove_tags`、`set_tags` 使用 `tags` 数组，最多 64 个标签，每个不超过 96 字节。`set_tags` 传空数组可清空。
- `classify` 使用 `category` 或 `content_type`。`reclassify` 重新按本地规则分类。
- `hide` 隐藏，`block` 还会阻止后续采集和导入，`restore` 恢复可见。操作可撤销，保留原数据。

`GET /api/export` 接受搜索筛选条件和排序，忽略分页并按 NDJSON 导出前 10000 条。`X-Has-More: true` 表示还有更多记录，可缩小筛选范围。导出结果可作为线索再次导入，不能恢复原始 .torrent。

## 导入

管理员可使用 `POST /api/import` 与 `POST /import`。整个请求使用 URL 上的 `scope`，缺省为公网。选择 `i2p` 时请显式指定 `?scope=i2p`。每条 JSON 中指定的 scope 须与请求一致。

- 原始 .torrent 字节，建议 `Content-Type: application/x-bittorrent`。也可上传单个 multipart 文件，文件须为第一个字段。
- UTF-8 磁力链接，每行一条，使用 `text/plain`。
- 逐行 JSON，使用 `application/x-ndjson`。支持 `infoHash` 或 `hash`、`name`、`size`、`private`、`source`，也可提供 `magnet`。哈希字段接受 40 或 64 位十六进制值。完整模式还可保存[分类、外部 ID 和日期提示](../internal/model/hint.go)，通过 `X-Import-Id` 或 `importId` 标记批次（最多 128 字节）。提示独立保存，不覆盖已验证的索引内容。

基本模式拒绝私有种子，磁力和 JSON 线索仅在已启用相应网络采集器时接收，不落盘。未启用采集时可导入非私有 .torrent。

HTTP 层最多接收 64 MiB，原始 .torrent 最大 32 MiB，文本单行须小于 1 MiB。解析器和本地队列还会检查元数据与资源限制。大批导入宜拆分发送。

磁力链接和 JSON 按输入顺序分组，每组至多 256 项且不超过 2 MiB，再提交到本地队列。整组校验失败时逐行重试，以便准确报告错误位置。队列容量不足时从未接收组的首个有效行继续，行号从 1 开始并计入空白行。此处的分组控制本地写入成本，ClickHouse 仍按独立的时间、条目数和字节阈值发送。

```powershell
Invoke-RestMethod "$base/api/import" -Method Post -Headers $headers -ContentType 'application/x-bittorrent' -InFile './sample.torrent'

$link = 'magnet:?xt=urn:btih:443c7602b4fde83d1154d6d9da48808418b181b6'
Invoke-RestMethod "$base/import?scope=public" -Method Post -Headers $headers -ContentType 'text/plain' -Body $link

$line = @{ infoHash = '443c7602b4fde83d1154d6d9da48808418b181b6'; name = 'Ubuntu 23.04'; source = 'archive'; size = 4932407296 } | ConvertTo-Json -Compress
Invoke-RestMethod "$base/import" -Method Post -Headers $headers -ContentType 'application/x-ndjson' -Body $line
```

**`accepted` 表示本地接收的记录数。** 写入 ClickHouse 由后台批处理完成。只有哈希或磁力链接的记录先作为线索保存，启用对应采集网络并成功获取、校验元数据后才会出现在正式索引中。仅含私有哈希的线索不会触发公网采集。重复提交同一记录可能多次计入 `accepted`。

| HTTP 状态 | 处理 |
|---|---|
| 202 | 全部接收，例如 `{"accepted":1,"rejected":0}` |
| 207 | 部分接收，`errors` 最多列出前 20 个错误行及原因 |
| 400、422 | 无内容、格式错误或没有可接收记录 |
| 413 | 超出请求、单行或文件限制，已接收的前缀不会回滚 |
| 503 | 队列背压。等待 `Retry-After`，从 `resume_line` 指定的原始行重新提交，第一行为 1 |

## Torznab 与 GraphQL

参见[客户端兼容性说明](compat.md)。Torznab 提供 `/torznab` 与 `/torznab/api`，支持通用及影视、音乐、书籍专用检索，具体以 `t=caps` 返回值为准。`POST /graphql` 支持查询、分面统计和受权限保护的标签与重分类操作。

## WebUI 开发与测试

仓库带有构建后的 `internal/httpapi/web/dist`。修改 Vue 3 / TypeScript 源码后，使用 Node.js 22.12+ 与 Go 运行以下命令，再重建 Go 可执行程序。前端构建会替换带哈希的资源文件，请等构建完成再运行 Go 编译或测试，避免内嵌资源读取中断。

```powershell
Set-Location internal/httpapi/web
npm ci
npm run build
npm test
```

浏览器测试使用本地 Chrome 的无头模式和临时回环 HTTP 服务。可以通过 `MH_CHROME_PATH` 指定可执行文件。测试后端使用受控样本，不连接公网或真实数据库。常规 API 测试可直接在项目根目录执行 `go test ./internal/httpapi`。
