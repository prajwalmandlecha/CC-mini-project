package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	_ "github.com/lib/pq"
)

type WikiPage struct {
	Title string `xml:"title"`
	NS    int    `xml:"ns"`
	ID    string `xml:"id"`
	Text  string `xml:"revision>text"`
}

type Article struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Text    string `json:"text"`
	Snippet string `json:"snippet"`
}

var (
	wikiLink     = regexp.MustCompile(`\[\[(?:[^\]|]*\|)?([^\]]*)\]\]`)
	wikiTemplate = regexp.MustCompile(`\{\{[^}]*\}\}`)
	wikiHeading  = regexp.MustCompile(`={2,}([^=]+)={2,}`)
	htmlTag      = regexp.MustCompile(`<[^>]+>`)
	wikiBold     = regexp.MustCompile(`'{2,3}`)
	extLink      = regexp.MustCompile(`\[https?://\S+[^\]]*\]`)
	wikiTable    = regexp.MustCompile(`(?m)^\s*[|!][^\n]*`)
	multiSpace   = regexp.MustCompile(`\s+`)
)

func cleanText(raw string) string {
	s := wikiLink.ReplaceAllString(raw, "$1")
	s = wikiTemplate.ReplaceAllString(s, " ")
	s = wikiHeading.ReplaceAllString(s, " $1 ")
	s = htmlTag.ReplaceAllString(s, " ")
	s = wikiBold.ReplaceAllString(s, "")
	s = extLink.ReplaceAllString(s, " ")
	s = wikiTable.ReplaceAllString(s, " ")
	return strings.TrimSpace(multiSpace.ReplaceAllString(s, " "))
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}


func main() {
	file, err := os.Open("/home/azureuser/webtrace/ingest/simplewiki-latest-pages-articles.xml")
	if err != nil {
		panic(err)
	}
	defer file.Close()

	out, err := os.Create("output.ndjson")
	if err != nil {
		panic(err)
	}
	defer out.Close()
	writer := bufio.NewWriter(out)

	db, err := sql.Open("postgres", "host=localhost user=webtrace password=webtrace123 dbname=webtrace sslmode=disable")
	if err != nil {
		panic(err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		panic(fmt.Sprintf("Cannot connect to postgres: %v", err))
	}
	fmt.Println("Postgres connected ✓")

	insertStmt, err := db.Prepare(`INSERT INTO documents (wiki_id, title, snippet, url)
		VALUES ($1,$2,$3,$4)
		ON CONFLICT DO NOTHING`)
	if err != nil {
		panic(err)
	}
	defer insertStmt.Close()

	decoder := xml.NewDecoder(file)
	count := 0
	inserted := int64(0)
	skipped := int64(0)

	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			panic(err)
		}
		switch se := token.(type) {
		case xml.StartElement:
			if se.Name.Local == "page" {
				page := WikiPage{}

				if err := decoder.DecodeElement(&page, &se); err != nil {
					fmt.Println("Error decoding page:", err)
					continue
				}

				if page.NS != 0 {
					continue
				}
				if strings.HasPrefix(page.Title, "Wikipedia:") {
					continue
				}
				if strings.HasPrefix(page.Title, "File:") {
					continue
				}

				text := cleanText(page.Text)
				if utf8.RuneCountInString(text) < 100 {
					continue
				}

				snippet := text
				if utf8.RuneCountInString(snippet) > 300 {
					snippet = truncateRunes(snippet, 300) + "..."
				}

				article := Article{
					ID:      page.ID,
					Title:   page.Title,
					Text:    text,
					Snippet: snippet,
				}

				line, err := json.Marshal(article)
				if err != nil {
					panic(err)
				}
				writer.Write(line)
				writer.WriteByte('\n')

				url := "https://simple.wikipedia.org/wiki/" + strings.ReplaceAll(page.Title, " ", "_")
				res, err := insertStmt.Exec(page.ID, page.Title, snippet, url)
				if err != nil {
					fmt.Fprintf(os.Stderr, "insert error (wiki_id=%q, title=%q): %v\n", page.ID, page.Title, err)
					continue
				}
				affected, err := res.RowsAffected()
				if err == nil {
					if affected > 0 {
						inserted += affected
					} else {
						skipped++
					}
				}

				count++
				if count%10000 == 0 {
					fmt.Printf("Parsed %d articles... (inserted=%d skipped=%d)\n", count, inserted, skipped)
					writer.Flush()
				}

			}

		}
	}
	writer.Flush()
	fmt.Printf("Done. Total articles: %d (inserted=%d skipped=%d)\n", count, inserted, skipped)
}
