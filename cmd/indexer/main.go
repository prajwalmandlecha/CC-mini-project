package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"unicode"

	"context"

	"github.com/go-redis/redis/v8"
	"github.com/reiver/go-porterstemmer"
)

// ------------------- types -------------------

type Job struct {
	WorkerID string `json:"worker_id"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
}

type Article struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type PostingEntry struct {
	DocID string  `json:"doc_id"`
	TF    float64 `json:"tf"`
}

// term → list of postings
type Index map[string][]PostingEntry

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

func safeStem(word string) (result string) {
	defer func() {
		if r := recover(); r != nil {
			result = "" // panic caught, skip this token
		}
	}()
	return porterstemmer.StemString(word)
}

// ------------------- tokenizer -------------------

func tokenize(text string) []string {
	words := strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})

	var tokens []string
	for _, w := range words {
		w = strings.ToLower(w)
		if len(w) < 3 {
			continue
		}
		if stopwords[w] {
			continue
		}

		// Skip tokens with non-ASCII characters — stemmer panics on them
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
		if stemmed == "" {
			continue
		}
		tokens = append(tokens, stemmed)
	}
	return tokens
}

// ------------------- HDFS helpers -------------------

const hdfsBase = "http://master:9870/webhdfs/v1"

func hdfsRead() (io.ReadCloser, error) {
	url := hdfsBase + "/webtrace/raw/articles.ndjson?op=OPEN&user.name=azureuser"
	resp, err := http.Get(url)
	if err != nil {
		return nil, fmt.Errorf("hdfs read: %w", err)
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("hdfs read status: %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func hdfsWrite(workerID string, data []byte) error {
	path := fmt.Sprintf("/webtrace/partial/%s/index.json", workerID)
	url := hdfsBase + path + "?op=CREATE&overwrite=true&user.name=azureuser"

	// Step 1: send CREATE — HDFS returns 307 redirect to the datanode
	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse // don't follow automatically
		},
	}

	req, _ := http.NewRequest("PUT", url, nil)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("hdfs create step1: %w", err)
	}
	resp.Body.Close()

	if resp.StatusCode != 307 {
		return fmt.Errorf("hdfs create expected 307, got %d", resp.StatusCode)
	}

	// Step 2: follow redirect manually with the actual data
	redirectURL := resp.Header.Get("Location")
	req2, _ := http.NewRequest("PUT", redirectURL, bytes.NewReader(data))
	req2.Header.Set("Content-Type", "application/json")

	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		return fmt.Errorf("hdfs create step2: %w", err)
	}
	defer resp2.Body.Close()

	// HDFS returns 201 Created on success
	if resp2.StatusCode != 201 {
		body, _ := io.ReadAll(resp2.Body)
		return fmt.Errorf("hdfs write failed status %d: %s", resp2.StatusCode, string(body))
	}
	return nil
}

// ------------------- main -------------------

func main() {
	ctx := context.Background()

	// 1. Connect to Redis and pop a job
	rdb := redis.NewClient(&redis.Options{
		Addr:     "master:6379",
		Password: "webtrace123",
	})
	defer rdb.Close()

	fmt.Println("Waiting for job from Redis...")
	result, err := rdb.BRPop(ctx, 0, "webtrace:jobs").Result()
	if err != nil {
		panic(fmt.Sprintf("Redis BRPop failed: %v", err))
	}

	// result[0] = key name, result[1] = value
	var job Job
	if err := json.Unmarshal([]byte(result[1]), &job); err != nil {
		panic(fmt.Sprintf("Job parse failed: %v", err))
	}
	fmt.Printf("Got job: worker=%s start=%d end=%d\n", job.WorkerID, job.Start, job.End)

	// 2. Open HDFS stream
	body, err := hdfsRead()
	if err != nil {
		panic(err)
	}
	defer body.Close()

	// 3. Stream through lines, process only our partition
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 10*1024*1024), 10*1024*1024)

	index := make(Index)
	lineNum := 0
	processed := 0

	for scanner.Scan() {
		if lineNum < job.Start {
			lineNum++
			continue
		}
		if lineNum >= job.End {
			break
		}

		line := scanner.Bytes()
		lineNum++

		var article Article
		if err := json.Unmarshal(line, &article); err != nil {
			fmt.Fprintf(os.Stderr, "unmarshal error line %d: %v\n", lineNum, err)
			continue
		}

		// 4. Tokenize, stem, count term frequencies
		tokens := tokenize(article.Text)
		if len(tokens) == 0 {
			continue
		}

		counts := make(map[string]int)
		for _, t := range tokens {
			counts[t]++
		}

		total := float64(len(tokens))
		for term, count := range counts {
			tf := float64(count) / total
			index[term] = append(index[term], PostingEntry{
				DocID: article.ID,
				TF:    tf,
			})
		}

		processed++
		if processed%10000 == 0 {
			fmt.Printf("[%s] Processed %d articles, index size: %d terms\n",
				job.WorkerID, processed, len(index))
		}
	}

	if err := scanner.Err(); err != nil {
		panic(fmt.Sprintf("Scanner error: %v", err))
	}

	fmt.Printf("[%s] Indexing done. %d articles, %d unique terms\n",
		job.WorkerID, processed, len(index))

	// 5. Serialize and write to HDFS
	fmt.Printf("[%s] Serializing index...\n", job.WorkerID)
	data, err := json.Marshal(index)
	if err != nil {
		panic(err)
	}
	fmt.Printf("[%s] Index size: %.1f MB, writing to HDFS...\n",
		job.WorkerID, float64(len(data))/1024/1024)

	if err := hdfsWrite(job.WorkerID, data); err != nil {
		panic(err)
	}
	fmt.Printf("[%s] Written to HDFS successfully\n", job.WorkerID)

	// 6. Signal completion to master
	rdb.RPush(ctx, "webtrace:done", job.WorkerID)
	fmt.Printf("[%s] Done signal sent to Redis\n", job.WorkerID)
}
