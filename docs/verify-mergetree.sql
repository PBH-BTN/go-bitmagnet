-- 仅在全新的 clickhouse-local 临时目录中运行。这里的字节串是合成标识，不是种子样本。
-- 无 DROP。下方强制合并只用于在同一次测试中观察合并前后两种状态。
SELECT version() AS clickhouse_version;

CREATE TABLE torrent_meta
(
    scope LowCardinality(String),
    torrent_id FixedString(32),
    v1 String,
    has_v2 UInt8,
    name String CODEC(ZSTD(3)),
    name_query String MATERIALIZED lowerUTF8(normalizeUTF8NFKC(name)),
    total_size UInt64,
    file_count UInt32,
    is_private UInt8,
    files Array(Tuple(path String, size UInt64)) CODEC(ZSTD(3)),
    retained UInt32 MATERIALIZED length(files),
    CONSTRAINT valid_hash CHECK length(v1) IN (0, 20) AND (length(v1) = 20 OR has_v2 = 1),
    CONSTRAINT valid_prefix CHECK retained <= file_count,
    INDEX idx_name name_query TYPE text(tokenizer = ngrams(2))
)
ENGINE = ReplacingMergeTree(retained)
ORDER BY (scope, torrent_id);

CREATE TABLE torrent_alias_v1
(
    scope LowCardinality(String),
    v1_digest FixedString(20),
    torrent_id FixedString(32)
)
ENGINE = ReplacingMergeTree
ORDER BY (scope, v1_digest, torrent_id);

CREATE MATERIALIZED VIEW derive_v1 TO torrent_alias_v1 AS
SELECT scope, toFixedString(v1, 20) AS v1_digest, torrent_id
FROM torrent_meta WHERE length(v1) = 20;

CREATE TABLE torrent_seen
(
    scope LowCardinality(String),
    torrent_id FixedString(32),
    source LowCardinality(String),
    first_seen SimpleAggregateFunction(min, DateTime64(3, 'UTC')),
    last_seen SimpleAggregateFunction(max, DateTime64(3, 'UTC'))
)
ENGINE = AggregatingMergeTree
ORDER BY (scope, torrent_id, source);

SYSTEM STOP MERGES torrent_meta;
SYSTEM STOP MERGES torrent_alias_v1;
SYSTEM STOP MERGES torrent_seen;

-- A 是 Hybrid。先写片段、再补全、再收到旧片段、再重放完整批次。
INSERT INTO torrent_meta SELECT 'public', SHA256('A'), SHA1('A'), 1, '测试 Linux', 30, 2, 0, [('a', 10)];
INSERT INTO torrent_meta SELECT 'public', SHA256('A'), SHA1('A'), 1, '测试 Linux', 30, 2, 0, [('a', 10), ('b', 20)];
INSERT INTO torrent_meta SELECT 'public', SHA256('A'), SHA1('A'), 1, '测试 Linux', 30, 2, 0, [('a', 10)];
INSERT INTO torrent_meta SELECT 'public', SHA256('A'), SHA1('A'), 1, '测试 Linux', 30, 2, 0, [('a', 10), ('b', 20)];

-- 另有纯 v1、纯 v2，以及另一网络下的同一条 A。
INSERT INTO torrent_meta SELECT 'public', SHA256('B'), SHA1('B'), 0, '测试 BSD', 30, 1, 0, [('c', 30)];
INSERT INTO torrent_meta SELECT 'public', SHA256('C'), '', 1, 'Other', 40, 1, 0, [('d', 40)];
INSERT INTO torrent_meta SELECT 'i2p', SHA256('A'), SHA1('A'), 1, '测试 Linux', 30, 2, 0, [('a', 10), ('b', 20)];
INSERT INTO torrent_seen SELECT 'public', SHA256('A'), 'dht', '2026-01-02 00:00:00.000', '2026-01-03 00:00:00.000';
INSERT INTO torrent_seen SELECT 'public', SHA256('A'), 'dht', '2025-12-31 00:00:00.000', '2026-01-01 00:00:00.000';
INSERT INTO torrent_seen SELECT 'public', SHA256('A'), 'dht', '2026-01-02 00:00:00.000', '2026-01-03 00:00:00.000';

CREATE VIEW checks AS
SELECT
    (SELECT count() FROM torrent_meta) AS physical,
    (SELECT count() FROM torrent_meta FINAL) AS logical,
    (SELECT count() FROM torrent_meta FINAL WHERE scope = 'public' AND has_v2 = 1) AS v2_count,
    (SELECT count() FROM torrent_alias_v1 FINAL) AS alias_count,
    (SELECT count() FROM torrent_alias_v1 FINAL
        WHERE scope = 'public' AND v1_digest = SHA1('A') AND torrent_id = SHA256('A')) AS hybrid_matches,
    (SELECT length(argMax(files, retained)) FROM torrent_meta
        WHERE scope = 'public' AND torrent_id = SHA256('A')) AS best_files,
    (SELECT count() FROM torrent_meta FINAL WHERE scope = 'public' AND retained < file_count
        SETTINGS optimize_move_to_prewhere_if_final = 0) AS incomplete,
    (SELECT count() FROM
        (SELECT torrent_id FROM torrent_meta WHERE scope = 'public' AND name_query LIKE '%测试%'
         GROUP BY torrent_id ORDER BY max(total_size) DESC, torrent_id ASC LIMIT 2)) AS page_items,
    (SELECT count() FROM torrent_seen) AS seen_rows,
    (SELECT min(first_seen) FROM torrent_seen) AS first_at,
    (SELECT max(last_seen) FROM torrent_seen) AS last_at;

CREATE VIEW verify AS
SELECT *, throwIf(logical != 4 OR v2_count != 2 OR alias_count != 3 OR hybrid_matches != 1
                  OR best_files != 2 OR incomplete != 0 OR page_items != 2
                  OR first_at != toDateTime64('2025-12-31 00:00:00', 3, 'UTC')
                  OR last_at != toDateTime64('2026-01-03 00:00:00', 3, 'UTC'),
                  'logical result mismatch') AS failed
FROM checks;

SELECT 'before' AS stage, *, throwIf(physical != 7 OR seen_rows != 3, 'unexpected initial parts')
FROM verify FORMAT Vertical;
EXPLAIN indexes = 1
SELECT torrent_id FROM torrent_meta WHERE scope = 'public' AND name_query LIKE '%测试%'
GROUP BY torrent_id ORDER BY max(total_size) DESC, torrent_id ASC LIMIT 2;

SYSTEM START MERGES torrent_meta;
SYSTEM START MERGES torrent_alias_v1;
SYSTEM START MERGES torrent_seen;
OPTIMIZE TABLE torrent_meta FINAL;
OPTIMIZE TABLE torrent_alias_v1 FINAL;
OPTIMIZE TABLE torrent_seen FINAL;
SELECT 'after' AS stage, *, throwIf(physical != 4 OR seen_rows != 1, 'unexpected merged parts')
FROM verify FORMAT Vertical;
