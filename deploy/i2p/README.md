# 与采集器一起部署 Java I2P Router

此 Compose 覆盖文件启动一个独立的 [Java I2P Router](https://github.com/i2p/i2p.i2p/blob/master/Docker.md)。它与 `harvester` 共享容器网络命名空间，SAM 的 TCP 7656 与 UDP 7655 使用两进程共享的 `127.0.0.1`。路由器控制台和 SAM 均不发布到宿主机。`network_mode` 不改变应用的 ClickHouse 路由。

## 运行

在项目根目录按主项目要求设置 `MH_SERVER_TOKEN` 和 `CLICKHOUSE_PASSWORD`。只想运行 I2P 采集时，再设 `MH_CRAWLER_ENABLED=false` 关闭公网 DHT。先验证 Compose 合并结果。第一条命令不启动容器。

```sh
docker compose -f compose.yml -f deploy/i2p/compose.override.yml config --quiet
```

以下操作会实际连接 I2P 网络，初始化路由器和应用的两套身份。

```sh
docker compose -f compose.yml -f deploy/i2p/compose.override.yml up -d --build
docker compose -f compose.yml -f deploy/i2p/compose.override.yml ps
docker compose -f compose.yml -f deploy/i2p/compose.override.yml logs -f i2p harvester
```

采集器先启动，等待路由器的 SAM 服务就绪，启动期间可能出现间隔 10 秒的连接重试。健康检查仅验证 [SAM 3.3 握手](https://i2p.net/en/docs/api/samv3/)。I2P 隧道可用性和已索引记录需要在应用侧另外确认。

`start.sh` 为全新路由器和已拆分的 `clients.config.d` 配置开启 SAM 自启，随后交给官方入口脚本。路由器使用 `i2p-router` 卷保存配置与身份，应用的 Destination 私钥保存在 `harvester-data` 卷的 `/app/data/i2p/destination.key`。请保护这两个卷。停止时保留卷，避免身份重建。

```sh
docker compose -f compose.yml -f deploy/i2p/compose.override.yml down
```

## 可选功能

- 默认不发布外部 I2NP 端口，路由器可能显示为防火墙后方。需要入站连接时，在自己的额外 Compose 文件中给 `i2p.environment.EXT_PORT` 指定空闲高端口，并在 **harvester** 服务上发布同号 TCP 和 UDP 端口。仅发布该 I2NP 端口。
- 默认不提供公共 Tracker 或 DHT 种子节点。按需导入带 I2P Tracker 的磁力链接。启用 I2P DHT 时同时配置 `MH_I2P_DHT_ENABLED=true` 和 `MH_I2P_DHT_BOOTSTRAP_NODES`，后者为 YAML 字符串数组，元素格式为 `节点名.i2p:查询端口`。可把这两个变量写入自定义 Compose 文件的 `harvester.environment`。修改后重新应用全部 Compose 文件。
- 自管现有 Router 时可跳过此覆盖文件，直接在 `config.yml` 配置 `i2p.router.mode: external`、SAM 地址、UDP 端口和回调 IP。TCP、UDP 双向都要可达。把 SAM 限制在受信任的独立网络内。

## 离线检查

官方镜像固定到已核对的摘要。在该镜像中 `/i2p/clients.config` 默认关闭 SAM。维护时可用 `--network none` 和 `--check-only` 检查新镜像中的启动模板及依赖文件，不启动 Java 路由器。

```sh
docker run --rm --network none --entrypoint /bin/sh \
  -v "$PWD/deploy/i2p/start.sh:/opt/mh-start-i2p.sh:ro" \
  geti2p/i2p@sha256:208428037722c04978608dac30abd24ec836da12c047068dae469e14d895ce71 \
  /opt/mh-start-i2p.sh --check-only
```
