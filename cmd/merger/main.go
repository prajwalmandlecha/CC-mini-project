package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
)

const (
	hdfsBase  = "http://master:9870/webhdfs/v1"
	hdfsUser  = "user.name=azureuser"
	totalDocs = 274351
)

type PostingEntry struct {
	DocID      string  `json:"doc_id"`
	TF         float64 `json:"tf"`
	TFIDFScore float64 `json:"tfidf"`
}

type PartialIndex map[string][]PostingEntry

func hdfsReadFile(path string) ([]byte, error) {
	url := fmt.Sprintf("%s%s?op=OPEN&%s", hdfsBase, path, hdfsUser)
	resp, err := http.Get(url)
	if err != nil {
		return nil, fmt.Errorf("hdfs read %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("hdfs read %s status: %d", path, resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func hdfsWriteFile(path string, data []byte) error {
	url := fmt.Sprintf("%s%s?op=CREATE&overwrite=true&%s", hdfsBase, path, hdfsUser)

	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, _ := http.NewRequest("PUT", url, nil)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("hdfs create step1: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 307 {
		return fmt.Errorf("expected 307, got %d", resp.StatusCode)
	}

	redirectURL := resp.Header.Get("Location")
	req2, _ := http.NewRequest("PUT", redirectURL, bytes.NewReader(data))
	req2.Header.Set("Content-Type", "application/json")

	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		return fmt.Errorf("hdfs create step2: %w", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != 201 {
		body, _ := io.ReadAll(resp2.Body)
		return fmt.Errorf("hdfs write status %d: %s", resp2.StatusCode, string(body))
	}
	return nil
}

func main() {
	// Step 1: Read both partial indexes from HDFS
	fmt.Println("Reading worker_a index from HDFS...")
	dataA, err := hdfsReadFile("/webtrace/partial/worker_a/index.json")
	if err != nil {
		panic(err)
	}
	fmt.Printf("worker_a: %.1f MB read\n", float64(len(dataA))/1024/1024)

	fmt.Println("Reading worker_b index from HDFS...")
	dataB, err := hdfsReadFile("/webtrace/partial/worker_b/index.json")
	if err != nil {
		panic(err)
	}
	fmt.Printf("worker_b: %.1f MB read\n", float64(len(dataB))/1024/1024)

	// Step 2: Unmarshal both
	fmt.Println("Unmarshalling worker_a...")
	var indexA PartialIndex
	if err := json.Unmarshal(dataA, &indexA); err != nil {
		panic(err)
	}
	dataA = nil // free memory

	fmt.Println("Unmarshalling worker_b...")
	var indexB PartialIndex
	if err := json.Unmarshal(dataB, &indexB); err != nil {
		panic(err)
	}
	dataB = nil // free memory

	fmt.Printf("worker_a terms: %d, worker_b terms: %d\n", len(indexA), len(indexB))

	// Step 3: Merge posting lists
	// Start with all of indexA, then merge in indexB
	fmt.Println("Merging indexes...")
	merged := make(PartialIndex, len(indexA))
	for term, postings := range indexA {
		merged[term] = postings
	}
	indexA = nil // free memory

	for term, postings := range indexB {
		merged[term] = append(merged[term], postings...)
	}
	indexB = nil // free memory

	fmt.Printf("Merged index: %d unique terms\n", len(merged))

	// Step 4: Compute TF-IDF for every posting
	// IDF = log(totalDocs / df)  where df = number of docs containing the term
	fmt.Println("Computing TF-IDF scores...")
	N := float64(totalDocs)

	for term, postings := range merged {
		df := float64(len(postings))
		idf := math.Log(N / df)

		for i := range postings {
			merged[term][i].TFIDFScore = postings[i].TF * idf
		}

		// Sort posting list by TF-IDF score descending
		sort.Slice(merged[term], func(i, j int) bool {
			return merged[term][i].TFIDFScore > merged[term][j].TFIDFScore
		})

		// Keep only top 1000 docs per term to save memory at query time
		if len(merged[term]) > 1000 {
			merged[term] = merged[term][:1000]
		}
	}

	// Step 5: Serialize and write final index to HDFS
	fmt.Println("Serializing final index...")
	finalData, err := json.Marshal(merged)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Final index size: %.1f MB\n", float64(len(finalData))/1024/1024)

	fmt.Println("Writing final index to HDFS...")
	if err := hdfsWriteFile("/webtrace/index/final.json", finalData); err != nil {
		panic(err)
	}

	fmt.Println("Merger complete. Final index written to /webtrace/index/final.json")

	// Step 6: Print some stats
	fmt.Printf("\n=== Stats ===\n")
	fmt.Printf("Total unique terms: %d\n", len(merged))

	// Show 5 sample terms and their top doc
	count := 0
	for term, postings := range merged {
		if count >= 5 {
			break
		}
		fmt.Printf("  '%s' → %d docs, top score: %.4f\n", term, len(postings), postings[0].TFIDFScore)
		count++
	}
}
