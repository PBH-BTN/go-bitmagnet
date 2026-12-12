CREATE TABLE IF NOT EXISTS torrent_meta (
  scope LowCardinality(String),
  torrent_id FixedString(32),
  v1 String,
  has_v2 UInt8,
  name String CODEC(ZSTD(3)),
  name_query String MATERIALIZED lowerUTF8(normalizeUTF8NFKC(name)),
  category LowCardinality(String),
  total_size UInt64,
  file_count UInt32,
  is_private UInt8,
  paths Array(String) CODEC(ZSTD(3)),
  sizes Array(UInt64),
  retained UInt32 MATERIALIZED length(paths),
  CONSTRAINT valid_hash CHECK length(v1) IN (0, 20) AND (length(v1) = 20 OR has_v2 = 1),
  CONSTRAINT valid_prefix CHECK retained <= file_count AND length(paths) = length(sizes),
  INDEX idx_name name_query TYPE text(tokenizer = ngrams(2))
) ENGINE = ReplacingMergeTree(retained) ORDER BY (scope, torrent_id);

CREATE TABLE IF NOT EXISTS torrent_alias_v1 (
  scope LowCardinality(String), v1_digest FixedString(20), torrent_id FixedString(32)
) ENGINE = ReplacingMergeTree ORDER BY (scope, v1_digest, torrent_id);

CREATE MATERIALIZED VIEW IF NOT EXISTS derive_v1 TO torrent_alias_v1 AS
SELECT scope, toFixedString(v1, 20) AS v1_digest, torrent_id
FROM torrent_meta WHERE length(v1) = 20;

CREATE TABLE IF NOT EXISTS torrent_seen (
  scope LowCardinality(String), torrent_id FixedString(32), source LowCardinality(String),
  first_seen SimpleAggregateFunction(min, DateTime64(3, 'UTC')),
  last_seen SimpleAggregateFunction(max, DateTime64(3, 'UTC'))
) ENGINE = AggregatingMergeTree ORDER BY (scope, torrent_id, source);

CREATE TABLE IF NOT EXISTS torrent_health (
  scope LowCardinality(String), torrent_id FixedString(32), source LowCardinality(String),
  observed DateTime64(3, 'UTC'), seeders UInt32, leechers UInt32
) ENGINE = ReplacingMergeTree(observed) ORDER BY (scope, torrent_id, source);

CREATE TABLE IF NOT EXISTS torrent_hints (
  scope LowCardinality(String), hash String, source LowCardinality(String),
  name String, total_size UInt64, is_private UInt8, observed DateTime64(3, 'UTC')
) ENGINE = ReplacingMergeTree(observed) ORDER BY (scope, hash, source);
