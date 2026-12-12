# 采集出口和独立数据库连接

将 [config.example.yml](../config.example.yml) 复制为 `config.yml`，修改 `network`。公网采集器使用 `dht`（多目标 UDP 和引导域名解析）与 `metadata`（到 Peer 的 TCP）。两条路由默认均为 `direct`，需要代理时分别指定。完整模式启用 [TMDB](classifier.md) 时还需显式指定 `network.routes.http`。当前公网爬虫不会主动联系 Tracker。I2P 使用[独立的 SAM 会话](../deploy/i2p/README.md)。

```yaml
network:
  routes:
    dht: wg
    metadata: socks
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
      dns: ["1.1.1.1"]
    proxy:
      type: http
      url: "http://127.0.0.1:7890"
    tail:
      type: tailscale
      hostname: magnet-harvester
      state_dir: ./data/tailscale
      auth_key: "${TS_AUTHKEY}"
      dns: ["1.1.1.1"]
      exit_node: "my-exit-node"
```

`dns` 示例需替换成允许从该出口访问的 DNS 服务器 IP，可带端口。域名引导时，隧道和代理通过同一出口进行 TCP DNS 查询。未配置 DNS 时只支持 IP 地址或由代理直接解析的 CONNECT 目标。代理服务器和 WireGuard 对端自身的域名以及 Tailscale 控制服务仍通过宿主机建链。

| 出口 | 限制与配置 |
|---|---|
| `direct` | 宿主网络和系统 DNS。可直接用作路由值 |
| `http` | `http://` 或 `https://`，端口必填，支持 Basic 凭证。普通 CONNECT 仅供 TCP。代理必须允许 Peer 目的端口 |
| `socks5` | 可用用户名和密码。域名默认交给 SOCKS5 解析，`remote_dns: false` 时通过配置的隧道 DNS 先解析。DHT 依赖 UDP ASSOCIATE，要求中继返回 IP 和端口，只支持未分片的 IP 数据报。控制连接断开后旧关联立即失效 |
| `wireguard` | 用户态隧道，配置文件支持 Address、PrivateKey、ListenPort、DNS、MTU 和一个或多个 Peer 的 PublicKey、PresharedKey、Endpoint、AllowedIPs、PersistentKeepalive。拒绝系统脚本和其他未知选项。`mtu`、`dns` 可从 YAML 覆盖。需要为各启用的地址族安排隧道地址和可达路由 |
| `tailscale` | 内嵌 [tsnet](https://pkg.go.dev/tailscale.com/tsnet) 节点。`control_url` 可指定协调服务。`exit_node` 接受已批准节点的名称、完整 DNS 名、IP 或稳定 ID，重名时使用 ID。后台每 2 秒检测所选节点，失效后关闭此出口的会话。外部 TCP 与 DNS 只使用虚拟网络栈，UDP 同样需要可用的虚拟路由 |

通用 `timeout_ms` 默认 15000。完整构建包含所有出口，`-tags light` 只保留直连、HTTP 和 SOCKS5。隧道不会修改宿主机路由。TCP 用户名密码认证在明文 HTTP 或 SOCKS5 连接上不提供机密性，请使用本地或受保护的代理链路。

## Tailscale 登录和出口选择

在 `transports` 中配置 `tail`。首次登录时可先让两条路由保留为 `direct`，仅执行下面两条管理命令，避免提前启动爬虫。指定 Auth Key 或根据 `login` 输出的链接交互登录。后续从私有状态目录恢复节点身份。

```sh
magnet-harvester -config config.yml network tailscale login tail
magnet-harvester -config config.yml network tailscale exits tail
```

将 `exit_node` 改成已批准的在线节点，把 `dht` 和 `metadata` 均改为 `tail`。也可通过 `MH_NETWORK_ROUTES_DHT`、`MH_NETWORK_ROUTES_METADATA` 和 `MH_NETWORK_TRANSPORTS_TAIL_EXIT_NODE` 覆盖。应先在 YAML 定义命名出口，目录和密钥文件使用相对于进程工作目录的路径，同一节点的状态目录不要由多个运行实例共享。

```sh
magnet-harvester -config config.yml config check
magnet-harvester -config config.yml network check
```

配置检查不拨号。网络检查会初始化所选出口并尝试建立已启用地址族的 DHT 套接字。它不验证远端收到的源地址、真实 DHT 回包、代理是否允许具体 Peer 端口或公网入站可达性。测试时请使用受控对端分别验证每个地址族。Docker 容器的 `127.0.0.1` 只对应自己的网络命名空间。挂载配置和密钥时使用容器内路径。

## ClickHouse

`network.routes.clickhouse` 会被拒绝。数据库 Native TCP、迁移和重放走独立的宿主网络连接，不读取上述出口选择。宿主机已有的透明代理或系统级 VPN 仍可能改变实际路径。
