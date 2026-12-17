package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rexagamer/matn"
)

// captureStdout executes fn while capturing writes to os.Stdout.
// Tests using this helper must not call t.Parallel() because os.Stdout is process-global.
func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()

	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe failed: %v", err)
	}
	os.Stdout = w

	var buf bytes.Buffer
	readDone := make(chan error, 1)
	go func() {
		_, copyErr := buf.ReadFrom(r)
		readDone <- copyErr
	}()

	runErr := fn()

	_ = w.Close()
	os.Stdout = orig

	copyErr := <-readDone
	_ = r.Close()
	if copyErr != nil {
		t.Fatalf("failed to read captured stdout: %v", copyErr)
	}

	return buf.String(), runErr
}

// createSampleSQLiteDB creates a temporary SQLite database populated with
// bilingual Persian/English e-commerce categories and products.
func createSampleSQLiteDB(t *testing.T) string {
	t.Helper()

	dbPath := filepath.Join(t.TempDir(), "shop.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open failed: %v", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Fatalf("db.Close failed: %v", closeErr)
		}
	}()

	schema := `
CREATE TABLE categories (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL
);
CREATE TABLE products (
	id TEXT NOT NULL,
	title TEXT NOT NULL,
	category TEXT NOT NULL,
	category_id INTEGER NOT NULL,
	description TEXT,
	in_stock INTEGER NOT NULL
);`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("create schema failed: %v", err)
	}

	seed := []string{
		`INSERT INTO categories (id, name) VALUES (1, 'گوشی موبایل'), (2, 'لوازم جانبی موبایل'), (3, 'لپ‌تاپ');`,
		`INSERT INTO products (id, title, category, category_id, description, in_stock) VALUES
			('101', 'گوشی موبایل سامسونگ گلکسی S24 اولترا 256 گیگابایت', 'گوشی موبایل', 1, 'پرچمدار سامسونگ با نمایشگر امولد و باتری قوی', 1),
			('103', 'قاب سیلیکونی اصلی گوشی‌های سامسونگ گلکسی S24', 'لوازم جانبی موبایل', 2, 'محافظ ضد ضربه مناسب گوشی سامسونگ', 1),
			('106', 'لپ‌تاپ اپل مک‌بوک ایر M3', 'لپ‌تاپ', 3, 'سبک و سریع مناسب برنامه‌نویسی', 0),
			('   ', 'رکورد با شناسه خالی برای تست رد شدن', 'متفرقه', 2, NULL, 1);`,
	}
	for _, stmt := range seed {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("seed SQLite failed: %v", err)
		}
	}

	return dbPath
}

func TestImportSQLiteTableAndQuery(t *testing.T) {
	dbPath := createSampleSQLiteDB(t)

	t.Run("table_import_and_bm25f_ranking", func(t *testing.T) {
		idxPath := filepath.Join(t.TempDir(), "table.idx")
		out, err := captureStdout(t, func() error {
			return runImport([]string{
				"--index", idxPath,
				"--sqlite", dbPath,
				"--table", "products",
				"--id", "id",
				"--fields", "title:3,category:2.5,description:1",
				"--batch-size", "2",
			})
		})
		if err != nil {
			t.Fatalf("runImport(--table) failed: %v", err)
		}
		if !strings.Contains(out, "Imported 3 documents (skipped 1 empty IDs)") {
			t.Errorf("unexpected import summary: %q", out)
		}

		idx, err := matn.Open(idxPath)
		if err != nil {
			t.Fatalf("matn.Open failed: %v", err)
		}
		if idx.Count() != 3 {
			t.Fatalf("Count() = %d, want 3", idx.Count())
		}

		wantWeights := map[string]float64{"title": 3.0, "category": 2.5, "description": 1.0}
		if got := idx.FieldWeights(); !reflect.DeepEqual(got, wantWeights) {
			t.Errorf("FieldWeights() = %+v, want %+v", got, wantWeights)
		}

		// Primary smartphone (101) must outrank phone case (103) under BM25F.
		hits := idx.Search("گوشي سامسنگ", nil)
		if len(hits) < 2 || hits[0].ID != "101" {
			t.Errorf("Search(\"گوشي سامسنگ\") = %+v, want 101 ranked first", hits)
		}
	})

	t.Run("custom_join_query_with_filter", func(t *testing.T) {
		idxPath := filepath.Join(t.TempDir(), "query.idx")
		query := `SELECT p.id, p.title, c.name AS category, p.description
			FROM products p
			JOIN categories c ON p.category_id = c.id
			WHERE p.in_stock = 1`

		_, err := captureStdout(t, func() error {
			return runImport([]string{
				"--index", idxPath,
				"--sqlite", dbPath,
				"--query", query,
				"--id", "id",
				"--fields", "title:3,category:2.5,description:1",
			})
		})
		if err != nil {
			t.Fatalf("runImport(--query) failed: %v", err)
		}

		idx, err := matn.Open(idxPath)
		if err != nil {
			t.Fatalf("matn.Open failed: %v", err)
		}
		// Only in-stock products with non-empty IDs (101 and 103) should be indexed.
		if idx.Count() != 2 {
			t.Fatalf("Count() = %d, want 2", idx.Count())
		}
		if hits := idx.Search("مک بوک", nil); len(hits) != 0 {
			t.Errorf("expected out-of-stock product 106 to be excluded, got %+v", hits)
		}
		if hits := idx.Search("گوشی", &matn.SearchOptions{Fields: []string{"category"}}); len(hits) != 1 || hits[0].ID != "101" {
			t.Errorf("joined category search = %+v, want only ID 101", hits)
		}
	})
}

func TestImportSQLiteSecurityAndReadOnly(t *testing.T) {
	dbPath := createSampleSQLiteDB(t)
	idxPath := filepath.Join(t.TempDir(), "sec.idx")

	// Reject SQL injection payloads in --table, --id, and --fields identifiers.
	injectionCases := []struct {
		name string
		args []string
	}{
		{
			name: "table_semicolon_drop",
			args: []string{"--index", idxPath, "--sqlite", dbPath, "--table", "products; DROP TABLE products--", "--id", "id", "--fields", "title:3"},
		},
		{
			name: "table_union_injection",
			args: []string{"--index", idxPath, "--sqlite", dbPath, "--table", "products UNION SELECT 1,2,3", "--id", "id", "--fields", "title:3"},
		},
		{
			name: "table_quote_breakout",
			args: []string{"--index", idxPath, "--sqlite", dbPath, "--table", `products" OR 1=1--`, "--id", "id", "--fields", "title:3"},
		},
		{
			name: "id_column_injection",
			args: []string{"--index", idxPath, "--sqlite", dbPath, "--table", "products", "--id", "id; DROP TABLE products", "--fields", "title:3"},
		},
		{
			name: "field_column_injection",
			args: []string{"--index", idxPath, "--sqlite", dbPath, "--table", "products", "--id", "id", "--fields", `title"; DROP TABLE products--:3`},
		},
	}

	for _, tc := range injectionCases {
		t.Run(tc.name, func(t *testing.T) {
			err := runImport(tc.args)
			if err == nil {
				t.Fatalf("expected SQL injection attempt %s to fail, but it succeeded", tc.name)
			}
			if !strings.Contains(err.Error(), "unsafe SQLite") {
				t.Errorf("error = %q, want message containing \"unsafe SQLite\"", err.Error())
			}
		})
	}

	// Enforce read-only / PRAGMA query_only protection even on arbitrary --query statements.
	mutatingQueries := []struct {
		name  string
		query string
	}{
		{name: "delete_rows", query: "DELETE FROM products"},
		{name: "drop_table", query: "DROP TABLE products"},
		{name: "update_rows", query: "UPDATE products SET title = 'tampered'"},
		{name: "insert_row", query: "INSERT INTO products (id, title, category, category_id, description, in_stock) VALUES ('999','x','y',1,'z',1)"},
	}

	for _, tc := range mutatingQueries {
		t.Run("readonly_"+tc.name, func(t *testing.T) {
			err := runImport([]string{
				"--index", idxPath,
				"--sqlite", dbPath,
				"--query", tc.query,
				"--id", "id",
				"--fields", "title:3",
			})
			if err == nil {
				t.Fatalf("expected read-only rejection for %q, but it succeeded", tc.query)
			}
		})
	}

	// Verify the source SQLite database was completely untouched.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("re-open SQLite failed: %v", err)
	}
	defer func() {
		_ = db.Close()
	}()

	var rowCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM products").Scan(&rowCount); err != nil {
		t.Fatalf("COUNT(*) failed (table may have been modified): %v", err)
	}
	if rowCount != 4 {
		t.Fatalf("products row count = %d, want 4", rowCount)
	}

	var title string
	if err := db.QueryRow("SELECT title FROM products WHERE id = '101'").Scan(&title); err != nil {
		t.Fatalf("SELECT title failed: %v", err)
	}
	if !strings.Contains(title, "سامسونگ") {
		t.Errorf("product 101 title was altered: %q", title)
	}
}

func TestImportCSVWithBOMAndCustomDelimiter(t *testing.T) {
	dir := t.TempDir()
	csvPath := filepath.Join(dir, "products.csv")
	idxPath := filepath.Join(dir, "csv.idx")

	// Prefix with UTF-8 BOM and use semicolon delimiter with a skipped empty SKU row.
	content := append([]byte(nil), utf8BOM...)
	content = append(content, []byte(
		"sku;title;brand\n"+
			"SKU-1;گوشی موبایل اپل آیفون ۱۵ پرومکس;اپل\n"+
			"SKU-2;هدفون بلوتوثی سونی WH1000XM5;سونی\n"+
			"  ;ردیف بدون شناسه;نامشخص\n",
	)...)
	if err := os.WriteFile(csvPath, content, 0o600); err != nil {
		t.Fatalf("WriteFile(csv) failed: %v", err)
	}

	out, err := captureStdout(t, func() error {
		return runImport([]string{
			"--index", idxPath,
			"--csv", csvPath,
			"--delimiter", ";",
			"--id", "sku",
			"--fields", "title:3,brand:2",
		})
	})
	if err != nil {
		t.Fatalf("runImport(--csv) failed: %v", err)
	}
	if !strings.Contains(out, "Imported 2 documents (skipped 1 empty IDs)") {
		t.Errorf("unexpected CSV import output: %q", out)
	}

	idx, err := matn.Open(idxPath)
	if err != nil {
		t.Fatalf("matn.Open failed: %v", err)
	}
	if idx.Count() != 2 {
		t.Fatalf("Count() = %d, want 2", idx.Count())
	}
	if hits := idx.Search("ایفون15", nil); len(hits) != 1 || hits[0].ID != "SKU-1" {
		t.Errorf("CSV search(\"ایفون15\") = %+v, want only SKU-1", hits)
	}
	if hits := idx.Search("سونی", &matn.SearchOptions{Fields: []string{"brand"}}); len(hits) != 1 || hits[0].ID != "SKU-2" {
		t.Errorf("CSV brand-scoped search = %+v, want only SKU-2", hits)
	}
}

func TestImportJSONLAndAppendMode(t *testing.T) {
	dir := t.TempDir()
	firstPath := filepath.Join(dir, "part1.jsonl")
	secondPath := filepath.Join(dir, "part2.jsonl")
	idxPath := filepath.Join(dir, "jsonl.idx")

	// Include UTF-8 BOM, blank lines, numeric IDs, and JSON array field values.
	part1 := append([]byte(nil), utf8BOM...)
	part1 = append(part1, []byte(
		`{"id": 101, "title": "گوشی موبایل سامسونگ گلکسی S24", "tags": ["پرچمدار", "5G"]}`+"\n\n"+
			`{"id": 102, "title": "لپ‌تاپ لنوو تینک‌پد", "tags": ["اداری", "سبک"]}`+"\n"+
			`{"id": "", "title": "باید رد شود", "tags": []}`+"\n",
	)...)
	if err := os.WriteFile(firstPath, part1, 0o600); err != nil {
		t.Fatalf("WriteFile(part1) failed: %v", err)
	}

	_, err := captureStdout(t, func() error {
		return runImport([]string{
			"--index", idxPath,
			"--jsonl", firstPath,
			"--id", "id",
			"--fields", "title:3,tags:1.5",
			"--batch-size", "1",
		})
	})
	if err != nil {
		t.Fatalf("first runImport(--jsonl) failed: %v", err)
	}

	// Append mode updates doc 102 and inserts doc 103 while preserving doc 101.
	part2 := `{"id": 102, "title": "لپ‌تاپ ایسوس راگ گیمینگ", "tags": ["گیمینگ"]}` + "\n" +
		`{"id": 103, "title": "ساعت هوشمند اپل واچ", "tags": ["ورزشی"]}` + "\n"
	if err := os.WriteFile(secondPath, []byte(part2), 0o600); err != nil {
		t.Fatalf("WriteFile(part2) failed: %v", err)
	}

	_, err = captureStdout(t, func() error {
		return runImport([]string{
			"--index", idxPath,
			"--jsonl", secondPath,
			"--id", "id",
			"--fields", "title:3,tags:1.5",
			"--append",
		})
	})
	if err != nil {
		t.Fatalf("append runImport(--jsonl) failed: %v", err)
	}

	idx, err := matn.Open(idxPath)
	if err != nil {
		t.Fatalf("matn.Open failed: %v", err)
	}
	if idx.Count() != 3 {
		t.Fatalf("Count() after append = %d, want 3", idx.Count())
	}
	// Array tag elements from part 1 must be searchable.
	if hits := idx.Search("پرچمدار", nil); len(hits) != 1 || hits[0].ID != "101" {
		t.Errorf("tag array search = %+v, want only 101", hits)
	}
	// Old title of doc 102 must have been replaced by upsert.
	if hits := idx.Search("لنوو", nil); len(hits) != 0 {
		t.Errorf("expected old term for updated doc 102 to be evicted, got %+v", hits)
	}
	if hits := idx.Search("ایسوس", nil); len(hits) != 1 || hits[0].ID != "102" {
		t.Errorf("updated doc 102 search = %+v, want only 102", hits)
	}
	if hits := idx.Search("واچ", nil); len(hits) != 1 || hits[0].ID != "103" {
		t.Errorf("appended doc 103 search = %+v, want only 103", hits)
	}
}

func TestSearchSuggestAndInfoCLI(t *testing.T) {
	dbPath := createSampleSQLiteDB(t)
	idxPath := filepath.Join(t.TempDir(), "cli.idx")

	_, err := captureStdout(t, func() error {
		return runImport([]string{
			"--index", idxPath,
			"--sqlite", dbPath,
			"--table", "products",
			"--id", "id",
			"--fields", "title:3,category:2.5,description:1",
		})
	})
	if err != nil {
		t.Fatalf("setup import failed: %v", err)
	}

	t.Run("search_json_fuzzy_and_ranking", func(t *testing.T) {
		out, err := captureStdout(t, func() error {
			return runSearch([]string{
				"--index", idxPath,
				"--json",
				"--limit", "5",
				"--q", "گوشي سامسنگ",
			})
		})
		if err != nil {
			t.Fatalf("runSearch(--json) failed: %v", err)
		}

		var resp struct {
			Query  string  `json:"query"`
			Total  int     `json:"total"`
			TookMS float64 `json:"took_ms"`
			Hits   []struct {
				ID    string  `json:"id"`
				Score float64 `json:"score"`
			} `json:"hits"`
		}
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("unmarshal search JSON failed: %v\noutput: %s", err, out)
		}
		if resp.Total < 2 || resp.Hits[0].ID != "101" {
			t.Errorf("search JSON hits = %+v, want >=2 hits with 101 first", resp)
		}
	})

	t.Run("search_positional_table_and_weight_override", func(t *testing.T) {
		out, err := captureStdout(t, func() error {
			return runSearch([]string{
				"--index", idxPath,
				"--weights", "title:0.1,category:0.1,description:10",
				"گوشی",
			})
		})
		if err != nil {
			t.Fatalf("runSearch(positional) failed: %v", err)
		}
		if !strings.Contains(out, "RANK") || !strings.Contains(out, "103") {
			t.Errorf("expected table output with boosted 103, got:\n%s", out)
		}
		// Verify 103 appears on rank 1 line.
		if !strings.Contains(out, "1     103") && !strings.Contains(out, "1\t103") {
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if len(lines) < 3 || !strings.Contains(lines[2], "103") {
				t.Errorf("expected 103 at rank 1 with description boost, got:\n%s", out)
			}
		}
	})

	t.Run("search_fuzzy_off_and_field_scope", func(t *testing.T) {
		out, err := captureStdout(t, func() error {
			return runSearch([]string{
				"--index", idxPath,
				"--json",
				"--fuzzy", "off",
				"--disable-prefix",
				"--q", "سامسنگ",
			})
		})
		if err != nil {
			t.Fatalf("runSearch(--fuzzy off) failed: %v", err)
		}
		if !strings.Contains(out, `"total": 0`) {
			t.Errorf("expected 0 hits with fuzzy=off, got: %s", out)
		}

		scopedOut, err := captureStdout(t, func() error {
			return runSearch([]string{
				"--index", idxPath,
				"--json",
				"--fields", "category",
				"--q", "گوشی",
			})
		})
		if err != nil {
			t.Fatalf("runSearch(--fields) failed: %v", err)
		}
		if !strings.Contains(scopedOut, `"total": 1`) || !strings.Contains(scopedOut, `"id": "101"`) {
			t.Errorf("expected only doc 101 for category-scoped search, got: %s", scopedOut)
		}
	})

	t.Run("suggest_json_and_text", func(t *testing.T) {
		out, err := captureStdout(t, func() error {
			return runSearch([]string{
				"--index", idxPath,
				"--suggest", "سا",
				"--json",
			})
		})
		if err != nil {
			t.Fatalf("runSearch(--suggest --json) failed: %v", err)
		}
		var resp struct {
			Prefix      string   `json:"prefix"`
			Suggestions []string `json:"suggestions"`
		}
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("unmarshal suggest JSON failed: %v", err)
		}
		if !reflect.DeepEqual(resp.Suggestions, []string{"سامسونگ"}) {
			t.Errorf("Suggestions = %#v, want [\"سامسونگ\"]", resp.Suggestions)
		}

		textOut, err := captureStdout(t, func() error {
			return runSearch([]string{
				"--index", idxPath,
				"--suggest", "گوشي",
			})
		})
		if err != nil {
			t.Fatalf("runSearch(--suggest text) failed: %v", err)
		}
		if !strings.Contains(textOut, "1. گوشی") {
			t.Errorf("expected normalized suggestion \"گوشی\", got:\n%s", textOut)
		}
	})

	t.Run("info_json_and_text", func(t *testing.T) {
		out, err := captureStdout(t, func() error {
			return runInfo([]string{"--json", idxPath})
		})
		if err != nil {
			t.Fatalf("runInfo(--json) failed: %v", err)
		}
		var meta indexInfoJSON
		if err := json.Unmarshal([]byte(out), &meta); err != nil {
			t.Fatalf("unmarshal info JSON failed: %v\noutput: %s", err, out)
		}
		if meta.FormatVersion != 2 || meta.DocCount != 3 || meta.TermCount == 0 || len(meta.Fields) != 3 {
			t.Errorf("unexpected info JSON metadata: %+v", meta)
		}

		textOut, err := captureStdout(t, func() error {
			return runInfo([]string{"--index", idxPath})
		})
		if err != nil {
			t.Fatalf("runInfo(text) failed: %v", err)
		}
		for _, want := range []string{"Format Version:", "v2", "Documents:", "Fields:", "title", "category", "description"} {
			if !strings.Contains(textOut, want) {
				t.Errorf("info text output missing %q:\n%s", want, textOut)
			}
		}
	})
}

func TestCLIValidationErrorsAndHelpers(t *testing.T) {
	dir := t.TempDir()
	idxPath := filepath.Join(dir, "err.idx")

	importErrCases := []struct {
		name string
		args []string
	}{
		{name: "missing_index", args: []string{"--csv", "a.csv", "--fields", "title:1"}},
		{name: "missing_fields", args: []string{"--index", idxPath, "--csv", "a.csv"}},
		{name: "no_source", args: []string{"--index", idxPath, "--fields", "title:1"}},
		{name: "multiple_sources", args: []string{"--index", idxPath, "--csv", "a.csv", "--jsonl", "b.jsonl", "--fields", "title:1"}},
		{name: "sqlite_both_table_and_query", args: []string{"--index", idxPath, "--sqlite", "a.db", "--table", "t", "--query", "SELECT 1", "--fields", "title:1"}},
		{name: "negative_batch_size", args: []string{"--index", idxPath, "--csv", "a.csv", "--fields", "title:1", "--batch-size", "0"}},
		{name: "invalid_field_weight", args: []string{"--index", idxPath, "--csv", "a.csv", "--fields", "title:-2"}},
		{name: "duplicate_field_name", args: []string{"--index", idxPath, "--csv", "a.csv", "--fields", "title:2,title:3"}},
		{name: "invalid_csv_delimiter", args: []string{"--index", idxPath, "--csv", "a.csv", "--delimiter", "::", "--fields", "title:1"}},
	}

	for _, tc := range importErrCases {
		t.Run("import_"+tc.name, func(t *testing.T) {
			if err := runImport(tc.args); err == nil {
				t.Errorf("runImport(%s) succeeded, want error", tc.name)
			}
		})
	}

	if err := runSearch([]string{"--index", filepath.Join(dir, "missing.idx"), "--q", "test"}); err == nil {
		t.Errorf("runSearch on missing index succeeded, want error")
	}
	if err := runInfo([]string{filepath.Join(dir, "missing.idx")}); err == nil {
		t.Errorf("runInfo on missing index succeeded, want error")
	}

	if r, err := parseSingleRune(`\t`); err != nil || r != '\t' {
		t.Errorf("parseSingleRune(\\t) = (%q, %v), want ('\\t', nil)", r, err)
	}
	if _, err := parseSingleRune("ab"); err == nil {
		t.Errorf("parseSingleRune(\"ab\") succeeded, want error")
	}
	if got := formatBytes(2 * 1024 * 1024); !strings.Contains(got, "2.00 MiB") {
		t.Errorf("formatBytes(2MiB) = %q", got)
	}
}
