# 内容分类与 TMDB 增强

`mode: full` 在本地读取种子名称和已保存的文件信息，提取标题、内容类型和发布属性。默认不访问外部元数据服务。`mode: basic` 跳过分类和增强。

## 本地识别

粗分类 `category` 来自完整文件树。`content_type` 会再考虑文件扩展名、各类型文件的字节数、名称中的关键词和发布格式。可用值包括 `movie`、`tv_show`、`music`、`audiobook`、`ebook`、`comic`、`game`、`software`、`xxx`、`other`。动画电影和动画剧集分别使用 `movie`、`tv_show`，并在 `genres` 中加入 `Animation`。

| 种子名称示例 | 本地识别结果 |
| --- | --- |
| `Into.the.Fog.2024.1080p.BluRay.x264.ENG.CHS-GRP.mkv` | 电影 Into the Fog，2024，1080p，BluRay，H.264，en 和 zh，发布组 GRP |
| `My.Show.S02E03.2160p.WEB-DL.H.265.DDP5.1-TEAM` | 剧集 My Show，第 2 季第 3 集，2160p，WEB-DL，H.265，发布组 TEAM |
| `【字幕组】风起 第二季 第十二集 [日语中字][1080P][HEVC].mp4` | 动画剧集 风起，第 2 季第 12 集，ja 和 zh |
| `Discovery (2022) {imdb-tt1234567} [tmdb-5678].mkv` | 电影 Discovery，2022，IMDb ID 为 tt1234567，TMDB ID 为 5678 |

`season` 和 `episode` 各保存一个整数，缺失时为 0。多集包不会把其中某个视频文件的集数当成整个包的集数。若种子名称未给出画质等属性，会尝试读取已保留的最大视频文件名。语言标签可能来自字幕或音轨。识别基于文本，无法验证实际媒体内容，`xxx` 也不提供可靠的内容过滤保证。

## 自定义规则

在 `config.yml` 中配置规则文件，路径相对于进程工作目录。

```yaml
mode: full
classifier:
  rules_file: rules.yml
  tmdb_key: ""
  language: zh-CN
```

也可使用环境变量 `MH_CLASSIFIER_RULES_FILE`。以下 `rules.yml` 将以 `Vault - ` 开头且包含 MKV 文件的收藏映射为动画剧集，将特定有声书系列单独归类。

```yaml
rules:
  - name_regex: '^Vault - (.+)$'
    category: video
    file_regex: '(?i)\.mkv$'
    min_size: 1048576
    content_type: tv_show
    title: '${1}'
    languages: [zh, ja]
    genres: [Animation]
  - name_regex: '^听书系列'
    content_type: audiobook
    languages: [zh]
```

- 先完成内置识别，再按 YAML 顺序只应用第一条匹配的规则。规则在启动时读取，修改后需重启。
- 条件为 `name_regex`、`file_regex`、`category`、`min_size` 和 `max_size`，至少填写一项，所有已填条件都必须成立。大小单位为字节，包含两个边界，`max_size: 0` 表示无上限。正则使用 Go 语法，分别匹配原始种子名和任一已保存的文件路径。文件列表截断时无法匹配被省略的路径。
- 至少设置一个输出字段，可用 `content_type`、`title`、`year`、`languages`、`genres`、`tmdb_id`、`imdb_id`。`title` 支持 `name_regex` 捕获组替换。列表整体替换，传 `[]` 可清空。语言使用两个小写字母。年份范围为 1800 到 2099。
- 每个规则文件只接受一个 YAML 文档，最大 1 MiB。合并后最多 256 条简易规则，每个正则最多 4096 字节，标题模板最多 256 字节。程序会拒绝未知字段和无效正则。

`classifier.auto_backfill` 默认开启，服务启动后会分别为两个索引补全缺失的本地分类。修改规则后，可先检查配置，再按需重算指定索引。重算会覆盖该索引已有的分类和手动修订，随后服务可重新增强符合条件的记录。

```powershell
.\magnet-harvester.exe --config config.yml config check
.\magnet-harvester.exe --config config.yml reprocess public
.\magnet-harvester.exe --config config.yml reprocess i2p
```

## 命名工作流和 CEL 条件

`default` 是默认的本地流程，依次执行 `classify`、`apply_filters` 和 `auto_match`。它保留中文和动画识别，删除仅由用户添加的 `keywords.banned`、`flags.delete_content_types` 或 `delete_xxx` 触发。`bitmagnet` 则执行[上游原始工作流](https://github.com/bitmagnet-io/bitmagnet/blob/e31b30d7351c269dc801876f92ebc59d31fee545/internal/classifier/classifier.core.yml)，包括内置禁词和文件大小门槛。**选择 `bitmagnet` 或加入 `delete` 前，请先确认删除条件，特别是对已有索引执行重算时。** 该脚本随 [MIT 许可声明](../internal/classifier/bitmagnet.LICENSE) 一同提供。

在 `config.yml` 选择流程。保留原来的简易规则时，可同时指定 `rules_file`。

```yaml
classifier:
  workflow: reading
  workflow_files: [classifier.yml]
  local_cache_size: 4096
  flags:
    tmdb_enabled: false
    delete_content_types: []
```

下例 `classifier.yml` 先运行默认分类，再为包含特定文档的种子加标签。若想在原始上游流程后打标签，可将 `run_workflow: default` 改为 `run_workflow: bitmagnet`。

```yaml
extensions:
  reports: [pdf, docx, odt]
keywords:
  reports: ['annual reports?', 'year #+']
flag_definitions:
  min_bytes: int
flags:
  min_bytes: 4096
actions:
  mark_report:
    - add_tag: [reading, reports]
    - set_content_type: ebook
workflows:
  reading:
    - run_workflow: default
    - if_else:
        condition:
          and:
            - not: "torrent.private"
            - "torrent.files.exists(f, f.size >= flags.min_bytes && f.extension in extensions.reports && f.basePath.matches(keywords.reports))"
        if_action: {run_action: mark_report}
```

读取顺序是内置文档、`workflow_files` 从左到右、`rules_file`、最后是主配置中的同名设置。只读取显式列出的路径。重名工作流和动作整体替换，关键词、扩展名和简易规则追加，标志值覆盖，同名标志定义必须同类型。主配置 `workflow` 优先于分类文件里的 `workflow`。可用 `.\magnet-harvester.exe --config config.yml classifier show` 检查合并结果。`rules_file` 可独立加载上游工作流文档。若该文档定义了 `workflows.default`，就会覆盖内置 `default`。

### 执行方式

| 动作 | 行为 |
| --- | --- |
| `if_else` | `condition` 可用 CEL 布尔表达式、`expression`、`and`、`or`、`not`，按结果运行可选的 `if_action` 或 `else_action` |
| `find_match`、`unmatched` | 按顺序尝试候选，未匹配时回滚该分支的标签、媒体字段及增强请求。全部未匹配时保留原结果。顶层未捕获的 `unmatched` 会报错 |
| `run_workflow` | 接受一个名称或名称列表，依次执行并传递结果。允许先引用后定义，禁止循环调用 |
| `add_tag`、`set_content_type` | 接受标签字符串或列表，并去重。类型采用上述枚举，`unknown` 映射到 `other` |
| `parse_date`、`parse_video_content` | 提取日期、年份或视频发布属性，未匹配时可由 `find_match` 捕获 |
| `attach_local_content_by_id`、`attach_local_content_by_search` | 优先使用当前记录已附加的内容，再按相同网络范围从本地内存缓存查询。不会逐条访问 ClickHouse |
| `attach_tmdb_content_by_id`、`attach_tmdb_content_by_search` | 在符合条件的电影或剧集上请求后台增强。成功表示已请求调度，当前流程中的后续条件看不到未来的 HTTP 结果 |
| `delete` | 立即结束流程，交给写入层丢弃新条目或处理已有记录 |
| 本项目扩展 | `actions` 定义可复用的动作序列，`run_action` 按名称调用。`remove_tag` 移除标签。`classify` 执行本地识别和简易规则，`apply_filters` 执行显式过滤条件，`auto_match` 先尝试本地匹配，未命中再申请外部增强 |

### 条件输入和边界

- `torrent` 包括 `infoHash`、`name`、`baseName`、`size`、`extension`、`filesCount`、`filesSize`、`fileExtensions`、`seeders`、`leechers`、`hasHint`、`hasHintedContentId`，也提供 `private`、`scope`、`tags`、`category`、`source`。`torrent.files` 的每项包含 `index`、`path`、`basePath`、`baseName`、`size`、`extension`、`fileType`。文件路径只来自保留的列表。无列表的单文件种子可用名称和总大小构造一项。
- `result` 包含 `contentType`、`hasAttachedContent`、`hasBaseTitle`、`year`、`languages`、`episodes`、`videoResolution`、`videoSource`、`videoCodec`、`video3d`、`releaseGroup`、`contentId`、`contentSource`，另有 `title`、`date`、`season`、`episode`、`tags`、`genres`、`tmdbId`、`imdbId` 等。使用 `contentType.movie`、`fileType.audio` 等枚举比较。季集按本项目单值模型生成，不能完整表达多季或多集集合。
- 支持 CEL 列表推导、字符串函数、`sum()`、`min()`、`max()`、`isSorted()`、`indexOf()`、`lastIndexOf()`。`kb`、`mb`、`gb` 使用十进制，`kib`、`mib`、`gib` 使用二进制。
- `keywords` 使用独立词匹配，小写字母忽略大小写，反斜线转义保留原字符。`*` 匹配零个以上字母或数字，`#` 匹配一位数字，空格匹配一个分隔符，`?`、`+`、`(a|b)` 支持可选、重复和分组。参见 [BitMagnet 分类器指南](https://bitmagnet.io/guides/classifier.html)。
- `flag_definitions` 可声明 `bool`、`int`、`string`、`string_list`、`content_type_list`。每项均须提供值。内置标志包括 `local_search_enabled`、`apis_enabled`、`tmdb_enabled`、`delete_xxx`、`delete_content_types`。重算时可强制禁用 API 或本地查找。私有、隐藏、屏蔽或 I2P 条目不能调度 TMDB。
- 每个引擎最多合并 16 个文件。最多 256 个工作流和自定义动作，单表达式最多 8192 字节。CEL 输入最多 16,384 个文件，路径合计 4 MiB。单表达式和单条记录的 CEL 成本上限分别为 200 万和 500 万，每条记录最多执行 4096 步。启动时检查字段、类型、未知动作和循环引用。工作流不能执行命令或访问任意文件。配置应来自可信管理员。

## 可选 TMDB

在 `full` 模式中设置 `MH_CLASSIFIER_TMDB_KEY`，并在已有网络配置中显式选择 `network.routes.http`。如需复用 `config.example.yml` 里的 HTTP 代理，请先确认 `proxy` 的地址和凭据，再启用以下配置。

```yaml
network:
  routes:
    http: proxy
  transports:
    proxy:
      type: http
      url: "http://127.0.0.1:7890"
```

`classifier.tmdb_key` 接受 API Read Access Token，支持裸令牌或带 `Bearer ` 前缀的令牌，也接受 32 位十六进制 v3 API key。建议使用访问令牌，便于避免查询串被代理日志记录。令牌放在请求头中，v3 key 作为 `api_key` 参数发送。配置详情可查阅 [TMDB 应用认证](https://developer.themoviedb.org/docs/authentication-application)。

增强只处理公开、非私有、未隐藏、未屏蔽的电影和剧集。上层调用方负责排除 I2P 和私有记录。网络请求通过显式传入的 HTTP 客户端发往 `https://api.themoviedb.org/3/`，禁止重定向。ClickHouse 连接不使用该客户端。

1. 有 TMDB ID 时直查，有 IMDb ID 时用 [外部 ID 检索](https://developer.themoviedb.org/reference/find-by-id)。
2. 其他情况下发送提取的标题、可用的年份和配置语言，分别调用 [电影搜索](https://developer.themoviedb.org/reference/search-movie) 或 [剧集搜索](https://developer.themoviedb.org/reference/search-tv)。只采用返回页中片名或原名规范化后相同、年份符合且唯一的非成人条目。同名或异译可能导致无匹配。请求不包含哈希或文件列表，提取的标题可能保留原名称中的其他文字。
3. 读取 [电影详情](https://developer.themoviedb.org/reference/movie-details) 或 [剧集详情](https://developer.themoviedb.org/reference/tv-series-details)，补充本地化片名、类型、外部 ID、简介、海报相对路径等。保留原有分辨率、季集和发布属性。未识别出音轨或字幕语言时使用原始语言。分类器不会下载海报。

每个引擎默认缓存 2048 个查询结果，命中缓存 6 小时，未匹配结果最多缓存 10 分钟。同一时刻对相同条目的请求会合并。每次增强最多等待 15 秒，每个 HTTP 请求至少间隔 250 毫秒，单个响应上限 1 MiB。出现 HTTP 429 时按 `Retry-After` 暂停后续请求，字段缺失时等待 1 分钟。相关限制可参考 [TMDB 速率限制](https://developer.themoviedb.org/docs/rate-limiting)。这些缓存仅保存在内存中，独立于 ClickHouse 写入缓存。

## 本地验证

```powershell
.\.tools\go\bin\go.exe test -mod=readonly -cover ./internal/classifier
```

测试使用进程内 HTTP 模拟响应，覆盖规则、并发合并、过期和淘汰、限流、重定向、凭据脱敏，无需 TMDB 密钥。
