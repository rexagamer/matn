package main

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rexagamer/matn"
	_ "modernc.org/sqlite"
)

const maxJSONLLineBytes = 10 << 20 // 10 MiB per JSONL record

var (
	utf8BOM      = []byte{0xEF, 0xBB, 0xBF}
	identPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

type importStats struct {
	Indexed int
	Skipped int
}

type batchFlusher struct {
	idx       *matn.Index
	batchSize int
	batch     []matn.FieldDocument
	stats     importStats
}

func newBatchFlusher(idx *matn.Index, batchSize int) *batchFlusher {
	return &batchFlusher{
		idx:       idx,
		batchSize: batchSize,
		batch:     make([]matn.FieldDocument, 0, batchSize),
	}
}

func (bf *batchFlusher) Add(id string, fields map[string]string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		bf.stats.Skipped++
		return nil
	}

	bf.batch = append(bf.batch, matn.FieldDocument{
		ID:     id,
		Fields: fields,
	})
	if len(bf.batch) >= bf.batchSize {
		return bf.Flush()
	}
	return nil
}

func (bf *batchFlusher) Flush() error {
	if len(bf.batch) == 0 {
		return nil
	}
	if err := bf.idx.AddFieldsBatch(bf.batch); err != nil {
		return err
	}
	bf.stats.Indexed += len(bf.batch)
	bf.batch = bf.batch[:0]
	return nil
}

func runImport(args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	indexPath := fs.String("index", "", "Destination .idx file path (required)")
	sqlitePath := fs.String("sqlite", "", "Source SQLite database path (opened strictly read-only)")
	tableName := fs.String("table", "", "SQLite table name (mutually exclusive with --query)")
	sqlQuery := fs.String("query", "", "Custom SQLite SELECT query (mutually exclusive with --table)")
	csvPath := fs.String("csv", "", "Source CSV file path")
	csvDelim := fs.String("delimiter", ",", "Single-character CSV field delimiter")
	jsonlPath := fs.String("jsonl", "", "Source JSON Lines (.jsonl) file path")
	idCol := fs.String("id", "id", "Column or JSON key holding the document ID")
	fieldsSpec := fs.String("fields", "", "Fields to index with optional weights (e.g. title:3,category:2.5,description:1)")
	appendMode := fs.Bool("append", false, "Upsert into an existing .idx file instead of rebuilding from scratch")
	batchSize := fs.Int("batch-size", 1000, "Number of documents per batch upsert")
	noStopwords := fs.Bool("no-stopwords", false, "Disable stop-word filtering when creating a new index")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	if *indexPath == "" {
		return errors.New("--index is required")
	}
	if *batchSize <= 0 {
		return errors.New("--batch-size must be positive")
	}
	if strings.TrimSpace(*idCol) == "" {
		return errors.New("--id cannot be empty")
	}

	sourceCount := 0
	if *sqlitePath != "" {
		sourceCount++
	}
	if *csvPath != "" {
		sourceCount++
	}
	if *jsonlPath != "" {
		sourceCount++
	}
	if sourceCount != 1 {
		return errors.New("specify exactly one source: --sqlite, --csv, or --jsonl")
	}

	fieldNames, weights, err := parseWeightedFields(*fieldsSpec)
	if err != nil {
		return fmt.Errorf("parse --fields: %w", err)
	}
	if len(fieldNames) == 0 {
		return errors.New("--fields is required (e.g. --fields title:3,category:2,description:1)")
	}

	var opts []matn.Option
	if *noStopwords {
		opts = append(opts, matn.WithoutStopwords())
	}
	if len(weights) > 0 {
		opts = append(opts, matn.WithFieldWeights(weights))
	}

	var idx *matn.Index
	if *appendMode {
		idx, err = matn.Open(*indexPath, opts...)
		if err != nil {
			return fmt.Errorf("open existing index %q: %w", *indexPath, err)
		}
	} else {
		idx = matn.New(opts...)
	}

	start := time.Now()
	flusher := newBatchFlusher(idx, *batchSize)

	switch {
	case *sqlitePath != "":
		err = importFromSQLite(*sqlitePath, *tableName, *sqlQuery, *idCol, fieldNames, flusher)
	case *csvPath != "":
		delim, delimErr := parseSingleRune(*csvDelim)
		if delimErr != nil {
			return fmt.Errorf("invalid --delimiter: %w", delimErr)
		}
		err = importFromCSV(*csvPath, delim, *idCol, fieldNames, flusher)
	case *jsonlPath != "":
		err = importFromJSONL(*jsonlPath, *idCol, fieldNames, flusher)
	}
	if err != nil {
		return err
	}

	if err := flusher.Flush(); err != nil {
		return err
	}

	if err := idx.SaveTo(*indexPath); err != nil {
		return fmt.Errorf("save index %q: %w", *indexPath, err)
	}

	info, err := os.Stat(*indexPath)
	if err != nil {
		return err
	}

	elapsed := time.Since(start)
	fmt.Printf("Imported %d documents (skipped %d empty IDs) into %s in %s\n",
		flusher.stats.Indexed, flusher.stats.Skipped, *indexPath, elapsed.Round(time.Millisecond))
	fmt.Printf("Total indexed docs: %d | File size: %s\n", idx.Count(), formatBytes(info.Size()))
	return nil
}

func importFromSQLite(dbPath, table, customQuery, idCol string, fieldNames []string, flusher *batchFlusher) error {
	if (table == "" && customQuery == "") || (table != "" && customQuery != "") {
		return errors.New("SQLite import requires exactly one of --table or --query")
	}

	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("SQLite database %q: %w", dbPath, err)
	}

	query := customQuery
	if table != "" {
		built, err := buildSafeSelectQuery(table, idCol, fieldNames)
		if err != nil {
			return err
		}
		query = built
	}

	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return fmt.Errorf("resolve SQLite path: %w", err)
	}

	// Open SQLite strictly read-only with busy_timeout so live databases are never locked for writes.
	uri := &url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(absPath),
		RawQuery: "mode=ro&_pragma=busy_timeout(5000)",
	}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return fmt.Errorf("open SQLite database: %w", err)
	}
	defer func() {
		_ = db.Close()
	}()

	// Pin to a single connection so PRAGMA query_only applies to every query.
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return fmt.Errorf("connect SQLite database: %w", err)
	}
	if _, err := db.Exec("PRAGMA query_only = ON;"); err != nil {
		return fmt.Errorf("enforce SQLite query_only pragma: %w", err)
	}

	rows, err := db.Query(query)
	if err != nil {
		return fmt.Errorf("execute SQLite query: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	cols, err := rows.Columns()
	if err != nil {
		return fmt.Errorf("read SQLite columns: %w", err)
	}

	idIdx, fieldIndices, err := resolveColumnIndices(cols, idCol, fieldNames)
	if err != nil {
		return err
	}

	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}

	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return fmt.Errorf("scan SQLite row: %w", err)
		}

		id := sqlValueToString(vals[idIdx])
		fields := make(map[string]string, len(fieldNames))
		for i, name := range fieldNames {
			fields[name] = sqlValueToString(vals[fieldIndices[i]])
		}

		if err := flusher.Add(id, fields); err != nil {
			return err
		}
	}

	return rows.Err()
}

func buildSafeSelectQuery(table, idCol string, fieldNames []string) (string, error) {
	if !identPattern.MatchString(table) {
		return "", fmt.Errorf("unsafe SQLite table identifier %q", table)
	}
	if !identPattern.MatchString(idCol) {
		return "", fmt.Errorf("unsafe SQLite column identifier %q", idCol)
	}

	seen := map[string]struct{}{idCol: {}}
	quotedCols := []string{quoteSQLIdent(idCol)}

	for _, name := range fieldNames {
		if !identPattern.MatchString(name) {
			return "", fmt.Errorf("unsafe SQLite column identifier %q", name)
		}
		if _, exists := seen[name]; !exists {
			seen[name] = struct{}{}
			quotedCols = append(quotedCols, quoteSQLIdent(name))
		}
	}

	return fmt.Sprintf("SELECT %s FROM %s", strings.Join(quotedCols, ", "), quoteSQLIdent(table)), nil
}

func quoteSQLIdent(ident string) string {
	return `"` + ident + `"`
}

func importFromCSV(csvPath string, delim rune, idCol string, fieldNames []string, flusher *batchFlusher) error {
	f, err := os.Open(csvPath)
	if err != nil {
		return fmt.Errorf("open CSV %q: %w", csvPath, err)
	}
	defer func() {
		_ = f.Close()
	}()

	br := stripUTF8BOM(bufio.NewReader(f))
	cr := csv.NewReader(br)
	cr.Comma = delim
	cr.FieldsPerRecord = -1

	header, err := cr.Read()
	if err != nil {
		return fmt.Errorf("read CSV header: %w", err)
	}
	for i := range header {
		header[i] = strings.TrimSpace(header[i])
	}

	idIdx, fieldIndices, err := resolveColumnIndices(header, idCol, fieldNames)
	if err != nil {
		return err
	}

	rowNum := 1
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read CSV row %d: %w", rowNum+1, err)
		}
		rowNum++

		id := ""
		if idIdx < len(rec) {
			id = rec[idIdx]
		}
		fields := make(map[string]string, len(fieldNames))
		for i, name := range fieldNames {
			colIdx := fieldIndices[i]
			if colIdx < len(rec) {
				fields[name] = rec[colIdx]
			}
		}

		if err := flusher.Add(id, fields); err != nil {
			return err
		}
	}

	return nil
}

func importFromJSONL(jsonlPath, idCol string, fieldNames []string, flusher *batchFlusher) error {
	f, err := os.Open(jsonlPath)
	if err != nil {
		return fmt.Errorf("open JSONL %q: %w", jsonlPath, err)
	}
	defer func() {
		_ = f.Close()
	}()

	br := stripUTF8BOM(bufio.NewReader(f))
	scanner := bufio.NewScanner(br)
	scanner.Buffer(make([]byte, 64*1024), maxJSONLLineBytes)

	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}

		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()

		var record map[string]any
		if err := dec.Decode(&record); err != nil {
			return fmt.Errorf("parse JSONL line %d: %w", lineNum, err)
		}

		id := jsonValueToString(record[idCol])
		fields := make(map[string]string, len(fieldNames))
		for _, name := range fieldNames {
			if rawVal, ok := record[name]; ok {
				fields[name] = jsonValueToString(rawVal)
			}
		}

		if err := flusher.Add(id, fields); err != nil {
			return err
		}
	}

	return scanner.Err()
}

func resolveColumnIndices(cols []string, idCol string, fieldNames []string) (int, []int, error) {
	colIndex := make(map[string]int, len(cols))
	for i, c := range cols {
		if _, exists := colIndex[c]; !exists {
			colIndex[c] = i
		}
	}

	idIdx, ok := colIndex[idCol]
	if !ok {
		return 0, nil, fmt.Errorf("ID column %q not found in source columns %v", idCol, cols)
	}

	fieldIndices := make([]int, len(fieldNames))
	for i, name := range fieldNames {
		idx, exists := colIndex[name]
		if !exists {
			return 0, nil, fmt.Errorf("field column %q not found in source columns %v", name, cols)
		}
		fieldIndices[i] = idx
	}

	return idIdx, fieldIndices, nil
}

func stripUTF8BOM(br *bufio.Reader) *bufio.Reader {
	if peek, err := br.Peek(len(utf8BOM)); err == nil && bytes.Equal(peek, utf8BOM) {
		_, _ = br.Discard(len(utf8BOM))
	}
	return br
}

func parseSingleRune(s string) (rune, error) {
	if s == `\t` {
		return '\t', nil
	}
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError || size != len(s) {
		return 0, fmt.Errorf("delimiter %q must be a single character", s)
	}
	return r, nil
}

func sqlValueToString(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case []byte:
		return string(val)
	case int64:
		return strconv.FormatInt(val, 10)
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(val)
	case time.Time:
		return val.Format(time.RFC3339)
	default:
		return fmt.Sprint(val)
	}
}

func jsonValueToString(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case json.Number:
		return val.String()
	case bool:
		return strconv.FormatBool(val)
	case []any:
		parts := make([]string, 0, len(val))
		for _, elem := range val {
			if s := strings.TrimSpace(jsonValueToString(elem)); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, " ")
	default:
		return fmt.Sprint(val)
	}
}
