package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/rexagamer/matn"
)

func runSearch(args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	indexPath := fs.String("index", "matn.idx", "Path to the .idx file")
	queryFlag := fs.String("q", "", "Search query (can also be passed as positional arguments)")
	suggestPrefix := fs.String("suggest", "", "Run autocomplete suggestion for this prefix instead of search")
	limit := fs.Int("limit", 0, "Maximum number of results (defaults to 10 for search, 5 for suggest)")
	matchAll := fs.Bool("match-all", false, "Require every query term to match (AND semantics)")
	fuzzyFlag := fs.String("fuzzy", "auto", "Fuzzy typo tolerance mode: auto, off, max1, max2")
	disablePrefix := fs.Bool("disable-prefix", false, "Disable automatic prefix expansion on the final query term")
	fieldsFlag := fs.String("fields", "", "Comma-separated field names to scope search (e.g. title,category)")
	weightsFlag := fs.String("weights", "", "Per-query field weight overrides (e.g. title:3,description:0.5)")
	jsonOut := fs.Bool("json", false, "Output results as JSON")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	if *limit < 0 {
		return errors.New("--limit must be non-negative")
	}

	if _, err := os.Stat(*indexPath); err != nil {
		return fmt.Errorf("index file %q: %w", *indexPath, err)
	}

	idx, err := matn.Open(*indexPath)
	if err != nil {
		return fmt.Errorf("open index %q: %w", *indexPath, err)
	}

	// Autocomplete suggestion mode.
	if *suggestPrefix != "" {
		start := time.Now()
		suggestions := idx.Suggest(*suggestPrefix, *limit)
		elapsed := time.Since(start)

		if suggestions == nil {
			suggestions = []string{}
		}
		if *jsonOut {
			return printJSON(map[string]any{
				"prefix":      *suggestPrefix,
				"suggestions": suggestions,
				"took_ms":     float64(elapsed.Microseconds()) / 1000.0,
			})
		}

		fmt.Printf("Suggestions for %q (%d results in %.3f ms):\n",
			*suggestPrefix, len(suggestions), float64(elapsed.Microseconds())/1000.0)
		for i, term := range suggestions {
			fmt.Printf("  %d. %s\n", i+1, term)
		}
		return nil
	}

	query := strings.TrimSpace(*queryFlag)
	if query == "" && fs.NArg() > 0 {
		query = strings.TrimSpace(strings.Join(fs.Args(), " "))
	}
	if query == "" {
		return errors.New("query is required (use --q \"...\", positional arguments, or --suggest)")
	}

	fuzzyMode, err := parseFuzzyMode(*fuzzyFlag)
	if err != nil {
		return err
	}

	var weightOverrides map[string]float64
	if *weightsFlag != "" {
		_, weightOverrides, err = parseWeightedFields(*weightsFlag)
		if err != nil {
			return fmt.Errorf("parse --weights: %w", err)
		}
	}

	opts := &matn.SearchOptions{
		Limit:         *limit,
		MatchAll:      *matchAll,
		Fuzzy:         fuzzyMode,
		DisablePrefix: *disablePrefix,
		Fields:        parseCSVList(*fieldsFlag),
		FieldWeights:  weightOverrides,
	}

	start := time.Now()
	hits := idx.Search(query, opts)
	elapsed := time.Since(start)

	if *jsonOut {
		type hitJSON struct {
			ID    string  `json:"id"`
			Score float64 `json:"score"`
		}
		items := make([]hitJSON, len(hits))
		for i, h := range hits {
			items[i] = hitJSON{ID: h.ID, Score: h.Score}
		}
		return printJSON(map[string]any{
			"query":   query,
			"total":   len(items),
			"took_ms": float64(elapsed.Microseconds()) / 1000.0,
			"hits":    items,
		})
	}

	fmt.Printf("Query: %q — %d hits in %.3f ms\n",
		query, len(hits), float64(elapsed.Microseconds())/1000.0)
	if len(hits) == 0 {
		return nil
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "RANK\tID\tSCORE")
	for i, h := range hits {
		fmt.Fprintf(tw, "%d\t%s\t%.4f\n", i+1, h.ID, h.Score)
	}
	return tw.Flush()
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
