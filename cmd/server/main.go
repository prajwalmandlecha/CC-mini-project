package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/go-redis/redis/v8"
	_ "github.com/lib/pq"
	"github.com/reiver/go-porterstemmer"
)

// ------------------- constants -------------------

const (
	hdfsBase  = "http://master:9870/webhdfs/v1"
	hdfsUser  = "user.name=azureuser"
	totalDocs = 274351
)

// ------------------- types -------------------

type PostingEntry struct {
	DocID      string  `json:"doc_id"`
	TF         float64 `json:"tf"`
	TFIDFScore float64 `json:"tfidf"`
}

type FinalIndex map[string][]PostingEntry

type SearchResult struct {
	DocID   string  `json:"doc_id"`
	Title   string  `json:"title"`
	Snippet string  `json:"snippet"`
	URL     string  `json:"url"`
	Score   float64 `json:"score"`
}

type SearchResponse struct {
	Query   string         `json:"query"`
	Results []SearchResult `json:"results"`
	TimeMs  int64          `json:"time_ms"`
	Cached  bool           `json:"cached"`
}

// ------------------- globals -------------------

var (
	index FinalIndex
	db    *sql.DB
	rdb   *redis.Client
	ctx   = context.Background()
)

// ------------------- stopwords -------------------

var stopwords = map[string]bool{
	"the": true, "is": true, "are": true, "was": true, "were": true,
	"be": true, "been": true, "being": true, "have": true, "has": true,
	"had": true, "do": true, "does": true, "did": true, "will": true,
	"would": true, "could": true, "should": true, "may": true, "might": true,
	"shall": true, "can": true, "a": true, "an": true, "and": true,
	"but": true, "or": true, "nor": true, "for": true, "yet": true,
	"so": true, "in": true, "on": true, "at": true, "to": true, "of": true,
	"up": true, "by": true, "as": true, "it": true, "its": true,
	"this": true, "that": true, "these": true, "those": true, "he": true,
	"she": true, "they": true, "we": true, "you": true, "i": true,
	"me": true, "my": true, "his": true, "her": true, "their": true,
	"our": true, "your": true, "from": true, "with": true, "not": true,
	"also": true, "which": true, "who": true, "what": true, "when": true,
	"where": true, "how": true, "all": true, "each": true, "both": true,
	"more": true, "other": true, "into": true, "than": true, "then": true,
	"about": true, "after": true, "before": true, "between": true,
	"one": true, "two": true, "three": true, "such": true, "over": true,
	"only": true, "same": true, "any": true, "many": true, "most": true,
}

// ------------------- tokenizer (same as indexer) -------------------

func safeStem(word string) (result string) {
	defer func() {
		if r := recover(); r != nil {
			result = ""
		}
	}()
	return porterstemmer.StemString(word)
}

func tokenizeQuery(query string) []string {
	words := strings.FieldsFunc(query, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})

	seen := make(map[string]bool)
	var tokens []string
	for _, w := range words {
		w = strings.ToLower(w)
		if len(w) < 3 {
			continue
		}
		if stopwords[w] {
			continue
		}
		isASCII := true
		for _, r := range w {
			if r > 127 {
				isASCII = false
				break
			}
		}
		if !isASCII {
			continue
		}
		stemmed := safeStem(w)
		if stemmed == "" || seen[stemmed] {
			continue
		}
		seen[stemmed] = true
		tokens = append(tokens, stemmed)
	}
	return tokens
}

// ------------------- HDFS loader -------------------

func loadIndex() error {
	fmt.Println("Loading final index from HDFS...")
	url := fmt.Sprintf("%s/webtrace/index/final.json?op=OPEN&%s", hdfsBase, hdfsUser)

	resp, err := http.Get(url)
	if err != nil {
		return fmt.Errorf("hdfs open: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return fmt.Errorf("hdfs status: %d", resp.StatusCode)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("hdfs read: %w", err)
	}
	fmt.Printf("Index downloaded: %.1f MB\n", float64(len(data))/1024/1024)

	if err := json.Unmarshal(data, &index); err != nil {
		return fmt.Errorf("unmarshal: %w", err)
	}
	fmt.Printf("Index loaded: %d unique terms\n", len(index))
	return nil
}

// ------------------- search logic -------------------

func search(query string) []SearchResult {
	terms := tokenizeQuery(query)
	if len(terms) == 0 {
		return nil
	}

	// Score accumulator: doc_id → cumulative TF-IDF score
	scores := make(map[string]float64)
	// Track how many query terms each doc matches
	termHits := make(map[string]int)

	for _, term := range terms {
		postings, ok := index[term]
		if !ok {
			continue
		}
		for _, p := range postings {
			scores[p.DocID] += p.TFIDFScore
			termHits[p.DocID]++
		}
	}

	// Boost documents that match more query terms
	for docID, hits := range termHits {
		if hits > 1 {
			boost := math.Log(float64(hits)+1) + 1.0
			scores[docID] *= boost
		}
	}

	// Sort by score
	type scoredDoc struct {
		DocID string
		Score float64
	}
	var ranked []scoredDoc
	for docID, score := range scores {
		ranked = append(ranked, scoredDoc{docID, score})
	}
	sort.Slice(ranked, func(i, j int) bool {
		return ranked[i].Score > ranked[j].Score
	})

	// Take top 10
	if len(ranked) > 10 {
		ranked = ranked[:10]
	}

	// Fetch metadata from Postgres
	results := make([]SearchResult, 0, len(ranked))
	for _, doc := range ranked {
		var title, snippet, url string
		err := db.QueryRow(
			`SELECT title, snippet, url FROM documents WHERE wiki_id = $1`,
			doc.DocID,
		).Scan(&title, &snippet, &url)
		if err != nil {
			continue
		}
		results = append(results, SearchResult{
			DocID:   doc.DocID,
			Title:   title,
			Snippet: snippet,
			URL:     url,
			Score:   doc.Score,
		})
	}
	return results
}

// ------------------- HTTP handler -------------------

func searchHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json")

	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		http.Error(w, `{"error":"missing q parameter"}`, 400)
		return
	}

	start := nowMs()

	// Check Redis cache
	cacheKey := "search:" + strings.ToLower(query)
	cached, err := rdb.Get(ctx, cacheKey).Result()
	if err == nil {
		// Cache hit
		elapsed := nowMs() - start
		// Inject cached=true and actual time into response
		var resp SearchResponse
		json.Unmarshal([]byte(cached), &resp)
		resp.Cached = true
		resp.TimeMs = elapsed
		json.NewEncoder(w).Encode(resp)
		return
	}

	// Cache miss — run search
	results := search(query)
	elapsed := nowMs() - start

	resp := SearchResponse{
		Query:   query,
		Results: results,
		TimeMs:  elapsed,
		Cached:  false,
	}

	// Store in Redis for 1 hour
	data, _ := json.Marshal(resp)
	rdb.Set(ctx, cacheKey, string(data), 3600*1e9)

	json.NewEncoder(w).Encode(resp)
}

func nowMs() int64 {
	return time.Now().UnixMilli()
}

// ------------------- main -------------------

func main() {
	var err error

	// Connect to Postgres
	db, err = sql.Open("postgres",
		"host=localhost user=webtrace password=webtrace123 dbname=webtrace sslmode=disable")
	if err != nil {
		panic(err)
	}
	if err := db.Ping(); err != nil {
		panic(fmt.Sprintf("postgres: %v", err))
	}
	fmt.Println("Postgres connected ✓")

	// Connect to Redis
	rdb = redis.NewClient(&redis.Options{
		Addr:     "localhost:6379",
		Password: "webtrace123",
	})
	if _, err := rdb.Ping(ctx).Result(); err != nil {
		panic(fmt.Sprintf("redis: %v", err))
	}
	fmt.Println("Redis connected ✓")

	// Load index from HDFS into memory
	if err := loadIndex(); err != nil {
		panic(err)
	}
	fmt.Println("Server ready ✓")

	// Routes
	http.HandleFunc("/search", searchHandler)
	http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"status":"ok","terms":%d}`, len(index))
	})

	fmt.Println("Listening on :8080")
	if err := http.ListenAndServe(":8080", nil); err != nil {
		panic(err)
	}
}
