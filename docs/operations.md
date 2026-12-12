# 运行与管理

搜索支持多个词、短语、排除词、括号、逻辑或、相邻词和通配符。可用 `(ubuntu | debian) !beta`、`"Big Buck Bunny"`、`linux . mint` 和 `desk*`。

完整模式的管理员可通过 `POST /api/import?index=true` 直接收录逐行 JSON。兼容路径 `POST /import` 在媒体类型为 `application/json` 时默认直接收录，可用 `index=false` 关闭。每行至少提供名称和哈希，建议同时提供大小和来源。未校验数据保存在 `torrent_imported`，返回 `unverified: true`，已验证记录优先。基本模式不开放此功能。

## 管理员任务

- `GET /api/jobs` 支持 `queues`、`statuses`、`limit`、`offset`、`sort` 和 `descending`。
- `POST /api/jobs/reprocess` 以 JSON 投递任务，例如 `{"scope":"public","content_types":["movie"],"batch_size":100,"chunk_size":10000,"apis_disabled":true}`。可指定 `classifier_workflow`、`classifier_flags`、`classifier_rematch`、`local_search_disabled` 和 `orphans`。
- `POST /api/jobs/purge` 例如 `{"statuses":["processed"]}`。空对象会清理所有未运行任务，正在执行的任务跳过。重新处理时设置 `purge=true` 也会清理旧任务。
- 任务在 WAL 旁的 `jobs.db` 保存，最多 512 个待处理任务和 10000 条完成或失败记录，失败最多重试两次。重启可从已保存游标继续。手动拆分 worker 时请在同一进程启用 `http_server,queue_server`。
- 离线执行 `magnet-harvester reprocess public` 需要独占本地状态目录。可通过 `magnet-harvester reprocess --server http://127.0.0.1:8080 --apisDisabled` 向运行中服务投递，管理员令牌取自配置或 `--token-env` 指定的环境变量。按哈希处理使用 `process --infoHash HASH`。

**永久删除**使用 `POST /api/manage` 的 `delete`，一次最多选择 100 个内部 ID。工作流中的 delete 也会删除符合条件的现有记录。操作会清理当前实例的本地待写数据，并在 ClickHouse 分表执行同步变更，需要 ALTER DELETE 权限。跨表不具备原子性，中断后需核对结果。请先备份，多个写入实例需协调暂停。长期排除请使用屏蔽。

## 统计与诊断

- 完整模式两种角色可用 `GET /api/metrics/torrents` 按来源和最后发现时间分桶，最后发现比首次发现晚超过一小时标记为更新。
- `GET /api/metrics/queue` 仅管理员使用，展示本机队列历史。两种接口都支持 `bucket_duration=minute|hour|day` 和 RFC3339 的 `start_time`、`end_time`，默认过去 24 小时。
- `GET /status` 提供健康状态，`/webui` 跳转至控制台。`GET /graphql` 打开查询编辑器，提交查询用 POST。
- `MH_SERVER_PPROF=true` 启用主端口下的 `/debug/pprof/`，默认关闭。需先设置管理员凭据。诊断数据可能包含敏感信息，请限制访问。
