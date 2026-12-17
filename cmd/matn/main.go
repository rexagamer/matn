// Command matn provides a single-binary CLI for running the matn HTTP search
// server, importing data from SQLite/CSV/JSONL, querying .idx files, and
// inspecting binary index metadata.
package main

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/rexagamer/matn"
)

// version can be overridden at build time via -ldflags "-X main.version=v0.4.0".
var version = "dev"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "serve":
		err = runServe(os.Args[2:])
	case "import":
		err = runImport(os.Args[2:])
	case "search":
		err = runSearch(os.Args[2:])
	case "info":
		err = runInfo(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Printf("matn %s\n", version)
		return
	case "help", "-h", "--help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "matn: unknown command %q\n\n", os.Args[1])
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprint(os.Stderr, `matn — embedded Persian/English full-text search engine CLI

Usage:
  matn <command> [flags]

Commands:
  serve    Start the HTTP JSON search & indexing server
  import   Import records from SQLite (read-only), CSV, or JSONL into a .idx file
  search   Query or run autocomplete suggestions against a .idx file
  info     Inspect binary .idx file metadata, schema, and token statistics
  version  Print CLI version

Run "matn <command> -h" for command-specific flags.
`)
}

// parseWeightedFields parses a comma-separated list of field specs in the form
// "name" or "name:weight" (e.g., "title:3,category:2.5,description:1").
// It returns ordered field names and a map of validated positive weights.
func parseWeightedFields(raw string) ([]string, map[string]float64, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil, nil
	}

	parts := strings.Split(raw, ",")
	names := make([]string, 0, len(parts))
	weights := make(map[string]float64, len(parts))

	for _, part := range parts {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}

		name := item
		weight := 1.0

		if colon := strings.LastIndexByte(item, ':'); colon != -1 {
			name = strings.TrimSpace(item[:colon])
			rawWeight := strings.TrimSpace(item[colon+1:])
			parsed, err := strconv.ParseFloat(rawWeight, 64)
			if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed <= 0 {
				return nil, nil, fmt.Errorf("invalid weight %q for field %q: must be a positive number", rawWeight, name)
			}
			weight = parsed
		}

		if name == "" {
			return nil, nil, fmt.Errorf("empty field name in spec %q", part)
		}
		if _, dup := weights[name]; dup {
			return nil, nil, fmt.Errorf("duplicate field name %q", name)
		}

		names = append(names, name)
		weights[name] = weight
	}

	return names, weights, nil
}

func parseCSVList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseFuzzyMode(raw string) (matn.FuzzyMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return matn.FuzzyAuto, nil
	case "off", "none":
		return matn.FuzzyOff, nil
	case "max1", "1":
		return matn.FuzzyMax1, nil
	case "max2", "2":
		return matn.FuzzyMax2, nil
	default:
		return matn.FuzzyAuto, fmt.Errorf("invalid fuzzy mode %q (expected auto, off, max1, or max2)", raw)
	}
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.2f MiB (%d bytes)", float64(n)/(1<<20), n)
	case n >= 1<<10:
		return fmt.Sprintf("%.2f KiB (%d bytes)", float64(n)/(1<<10), n)
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}
