# WebTrace

WebTrace is a distributed Wikipedia search engine prototype built in Go. It ingests Simple English Wikipedia articles, builds a TF-IDF inverted index across worker processes, stores index files in HDFS through WebHDFS, and serves ranked search results through an HTTP API with Redis caching and a React search UI.

## Features

- Parses SimpleWiki XML dumps into cleaned NDJSON articles
- Stores document metadata in PostgreSQL
- Uses Redis as a distributed job queue for index workers
- Builds partial inverted indexes from article partitions
- Stores partial and final indexes in HDFS through WebHDFS
- Merges worker indexes and computes TF-IDF scores
- Serves search results through a Go HTTP API
- Caches repeated queries in Redis
- Provides a React/Vite frontend with debounced search, snippets, result scores, and cache-hit display

## Architecture

```text
SimpleWiki XML dump
        |
        v
+----------------+
| Go Ingestor    |
| XML -> NDJSON  |
| metadata -> PG |
+----------------+
        |
        v
 HDFS /webtrace/raw/articles.ndjson
        |
        v
+----------------+        +----------------+
| Redis Job Queue| -----> | Go Indexers    |
+----------------+        | tokenize/stem  |
                          | build partial  |
                          +----------------+
                                  |
                                  v
                    HDFS /webtrace/partial/*/index.json
                                  |
                                  v
                          +----------------+
                          | Go Merger      |
                          | TF-IDF scoring |
                          +----------------+
                                  |
                                  v
                       HDFS /webtrace/index/final.json
                                  |
                                  v
+-------------+        +----------------+        +--------------+
| React UI    | -----> | Go Search API  | -----> | PostgreSQL   |
| webtrace-ui |        | Redis cache    |        | metadata     |
+-------------+        +----------------+        +--------------+
```

## Tech Stack

- **Backend:** Go
- **Frontend:** React, Vite
- **Search:** TF-IDF inverted index
- **Storage:** HDFS via WebHDFS
- **Queue and cache:** Redis
- **Metadata database:** PostgreSQL
- **Text processing:** tokenization, stopword removal, Porter stemming

## Repository Structure

```text
.
├── cmd/
│   ├── ingest/   # Parses SimpleWiki XML, writes NDJSON, inserts metadata
│   ├── indexer/  # Worker process that builds partial inverted indexes
│   ├── merger/   # Merges partial indexes and computes TF-IDF
│   └── server/   # Search API with Redis cache and Postgres metadata lookup
├── webtrace-ui/  # React frontend
├── go.mod
└── README.md
```

## Pipeline

### 1. Ingest Wikipedia Articles

The ingestor reads a SimpleWiki XML dump, removes wiki markup, skips non-article pages, writes cleaned articles to NDJSON, and stores article metadata in PostgreSQL.

Output:

```text
output.ndjson
PostgreSQL documents table
```

Expected article format:

```json
{
  "id": "123",
  "title": "Example Article",
  "text": "Cleaned article text...",
  "snippet": "Short preview..."
}
```

### 2. Upload Raw Articles To HDFS

The index workers expect articles at:

```text
/webtrace/raw/articles.ndjson
```

### 3. Push Worker Jobs To Redis

Each indexer consumes a job from the Redis list:

```text
webtrace:jobs
```

Example job:

```json
{
  "worker_id": "worker_a",
  "start": 0,
  "end": 137175
}
```

### 4. Run Index Workers

Each worker reads its assigned article range, tokenizes text, removes stopwords, stems terms, calculates term frequency, and writes a partial index to HDFS:

```text
/webtrace/partial/{worker_id}/index.json
```

### 5. Merge Indexes

The merger reads partial indexes, combines posting lists, computes TF-IDF scores, keeps the top postings for each term, and writes the final index:

```text
/webtrace/index/final.json
```

### 6. Serve Search API

The server loads the final index from HDFS, connects to PostgreSQL for document metadata, and caches repeated searches in Redis.

Endpoints:

```text
GET /health
GET /search?q=<query>
```

Example response:

```json
{
  "query": "solar system",
  "results": [
    {
      "doc_id": "123",
      "title": "Solar System",
      "snippet": "The Solar System is...",
      "url": "https://simple.wikipedia.org/wiki/Solar_System",
      "score": 0.824
    }
  ],
  "time_ms": 18,
  "cached": false
}
```

## Frontend

The frontend is in `webtrace-ui`.

```sh
cd webtrace-ui
npm install
npm run dev
```

Set the backend URL with:

```sh
VITE_API_URL=http://localhost:8080
```

## Local Development Notes

This project was built as a distributed systems / cloud computing project. The current code expects a cluster-style environment with:

- HDFS/WebHDFS available
- Redis available
- PostgreSQL available
- SimpleWiki XML dump downloaded locally or uploaded to the expected path

Some connection values are currently hardcoded for the original VM setup and should be moved to environment variables before reuse.

## Current Limitations

- HDFS, Redis, and PostgreSQL connection values are hardcoded in some files
- Merger currently expects two worker indexes: `worker_a` and `worker_b`
- No Docker Compose setup is included yet
- No automated test suite is included
- The search index is loaded into memory at server startup
- Ranking uses TF-IDF, not BM25 or semantic search

## Future Improvements

- Move all infrastructure settings to environment variables
- Add Docker Compose for Redis, PostgreSQL, and local services
- Support dynamic worker counts in the merger
- Add BM25 ranking
- Add API pagination
- Add basic smoke tests for ingest, indexing, and search
- Add deployment and runbook docs
