# 登录与权限

程序提供两个独立的角色，各可配置一个密码账号和一个 API 令牌。两种登录方式可同时使用。配置中出现任一凭据即开启鉴权，未配置的账号或令牌不可用。只设置只读凭据可部署只读实例。

**默认仅监听 127.0.0.1。** 无凭据时本机可直接以管理员身份使用。主服务或指标服务监听非回环地址时，程序会拒绝无凭据启动。若通过代理把本机端口发布到外网，请先启用鉴权并配置 HTTPS。

## 配置示例

使用 PowerShell 7 在本机设置管理员和只读账号。密码通过标准输入交给 `password-hash`，命令输出 bcrypt 哈希，成本参数为 12，输入需为 1 至 72 字节。下面的环境变量只在本次会话内有效。

```powershell
$env:MH_SERVER_PASSWORD_HASH = (Read-Host '管理员密码' -MaskInput) | .\bin\magnet-harvester.exe password-hash
$env:MH_SERVER_READER_PASSWORD_HASH = (Read-Host '只读密码' -MaskInput) | .\bin\magnet-harvester.exe password-hash
.\bin\magnet-harvester.exe config check
.\bin\magnet-harvester.exe run
```

也可将哈希值保存到本机 `config.yml`。下面的占位符需替换成上述命令的输出。每个账号只能选用明文密码或哈希中的一种。使用 Compose 时可在 `.env` 中用单引号包裹哈希值以保留其中的美元符号。环境变量优先，重启后生效。

```yaml
server:
  listen: "127.0.0.1:8080"
  username: admin
  password_hash: '<管理员 bcrypt 哈希>'
  reader_username: reader
  reader_password_hash: '<只读 bcrypt 哈希>'
  session_minutes: 720
  secure_cookie: false
```

| 配置键（位于 server 下） | 环境变量 | 用途 |
|---|---|---|
| `username`、`reader_username` | `MH_SERVER_USERNAME`、`MH_SERVER_READER_USERNAME` | 默认分别为 `admin`、`reader`，启用密码登录时两者须不同 |
| `password`、`reader_password` | `MH_SERVER_PASSWORD`、`MH_SERVER_READER_PASSWORD` | 直接传入密码，默认均为空 |
| `password_hash`、`reader_password_hash` | `MH_SERVER_PASSWORD_HASH`、`MH_SERVER_READER_PASSWORD_HASH` | bcrypt 密码哈希 |
| `token`、`reader_token` | `MH_SERVER_TOKEN`、`MH_SERVER_READER_TOKEN` | 管理员和只读 API 令牌，两者须不同 |
| `session_minutes` | `MH_SERVER_SESSION_MINUTES` | 会话有效期，1 至 43200 分钟，默认 720 |
| `secure_cookie` | `MH_SERVER_SECURE_COOKIE` | 在 HTTPS 反向代理后设为 true，仅通过 HTTPS 发送会话 Cookie |

## 权限范围

| 操作 | 只读 | 管理员 |
|---|---|---|
| 搜索、查看详情、导出可见记录、查询运行状态与指标 | 允许 | 允许 |
| 查询已隐藏或屏蔽的记录 | 拒绝 | 完整模式允许 |
| 导入 .torrent、磁力和 NDJSON | 拒绝 | 允许，遵守模式限制 |
| 修改标签、分类、屏蔽状态和 GraphQL 管理操作 | 拒绝 | 完整模式允许 |

两个角色都能访问公网和 I2P 范围。完整模式手动导入的私有种子也对只读账号可见。`private` 是种子的属性，不提供用户隔离。静态资源、`/healthz`、`/readyz` 和会话登录入口可匿名访问。

## 浏览器与 API

- `GET /api/session` 返回 `authenticated`、`role`、`mode`、`password_enabled` 和 `token_enabled`。
- `POST /api/session` 接收 JSON 字段 `username` 和 `password`。成功后设置 HttpOnly、SameSite=Strict 的 `mh_session` Cookie。在 TLS 连接上或启用 `secure_cookie` 时添加 Secure。服务端在内存中最多保留 4096 个会话，到期或服务重启后需重新登录。多副本部署需让同一用户持续访问同一实例。
- 密码登录每个直连 IP 每分钟最多尝试 10 次，成功时重置计数，最多并发验证 4 次。代理后的用户可能共享同一限额。服务未读取转发头中的客户端地址。
- `DELETE /api/session` 立即注销当前密码会话。使用令牌登录时，控制台将令牌保存于本标签页的 sessionStorage，退出会清除本地副本。要吊销令牌须更换配置并重启。
- 程序调用使用 `Authorization: Bearer <token>` 或 `X-API-Key`。只有 Torznab 接受 URL 中的 `apikey`，可为 Servarr 配置只读令牌。避免把 URL 中的令牌写入日志。单独的 `metrics.listen` 端口不共享主服务的会话，启用鉴权后请给指标客户端配置令牌。

有关登录和会话的部署建议，见 OWASP 的[身份验证指南](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)和[会话管理指南](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)。
