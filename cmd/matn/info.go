package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/rexagamer/matn/internal/storage"
)

type fieldInfoJSON struct {
	ID          int     `json:"id"`
	Name        string  `json:"name"`
	Weight      float64 `json:"weight"`
	TotalTokens uint64  `json:"total_tokens"`
}

type indexInfoJSON struct {
	Path             string          `json:"path"`
	SizeBytes        int64           `json:"size_bytes"`
	FormatVersion    uint16          `json:"format_version"`
	DocCount         int             `json:"doc_count"`
	TermCount        int             `json:"term_count"`
	TotalTokens      uint64          `json:"total_tokens"`
	AvgTokensPerDoc  float64         `json:"avg_tokens_per_doc"`
	BM25K1           float64         `json:"bm25_k1"`
	BM25B            float64         `json:"bm25_b"`
	DisableStopwords bool            `json:"disable_stopwords"`
	Fields           []fieldInfoJSON `json:"fields"`
}

func runInfo(args []string) error {
	fs := flag.NewFlagSet("info", flag.ContinueOnError)
	indexPath := fs.String("index", "", "Path to the .idx file (can also be passed as the first positional argument)")
	jsonOut := fs.Bool("json", false, "Output metadata as JSON")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	path := *indexPath
	if path == "" && fs.NArg() > 0 {
		path = fs.Arg(0)
	}
	if path == "" {
		path = "matn.idx"
	}

	stat, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat %q: %w", path, err)
	}

	snap, err := storage.LoadFile(path)
	if err != nil {
		return fmt.Errorf("load %q: %w", path, err)
	}

	var avgTokens float64
	if len(snap.Docs) > 0 {
		avgTokens = float64(snap.TotalTokens) / float64(len(snap.Docs))
	}

	fields := make([]fieldInfoJSON, len(snap.Fields))
	for i, f := range snap.Fields {
		fields[i] = fieldInfoJSON{
			ID:          i,
			Name:        f.Name,
			Weight:      f.Weight,
			TotalTokens: f.TotalTokens,
		}
	}

	if *jsonOut {
		return printJSON(indexInfoJSON{
			Path:             path,
			SizeBytes:        stat.Size(),
			FormatVersion:    storage.FormatVersion,
			DocCount:         len(snap.Docs),
			TermCount:        len(snap.Terms),
			TotalTokens:      snap.TotalTokens,
			AvgTokensPerDoc:  avgTokens,
			BM25K1:           snap.BM25K1,
			BM25B:            snap.BM25B,
			DisableStopwords: snap.DisableStopwords,
			Fields:           fields,
		})
	}

	stopwordsStatus := "enabled"
	if snap.DisableStopwords {
		stopwordsStatus = "disabled"
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "File:\t%s\n", path)
	fmt.Fprintf(tw, "Size:\t%s\n", formatBytes(stat.Size()))
	fmt.Fprintf(tw, "Format Version:\tv%d\n", storage.FormatVersion)
	fmt.Fprintf(tw, "Documents:\t%d\n", len(snap.Docs))
	fmt.Fprintf(tw, "Unique Terms:\t%d\n", len(snap.Terms))
	fmt.Fprintf(tw, "Total Tokens:\t%d (avg %.2f/doc)\n", snap.TotalTokens, avgTokens)
	fmt.Fprintf(tw, "BM25 Parameters:\tk1=%.2f, b=%.2f\n", snap.BM25K1, snap.BM25B)
	fmt.Fprintf(tw, "Stopwords:\t%s\n", stopwordsStatus)
	if err := tw.Flush(); err != nil {
		return err
	}

	if len(fields) == 0 {
		return nil
	}

	fmt.Println("\nFields:")
	ftw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(ftw, "ID\tNAME\tWEIGHT\tTOKENS")
	for _, f := range fields {
		fmt.Fprintf(ftw, "%d\t%s\t%.2f\t%d\n", f.ID, f.Name, f.Weight, f.TotalTokens)
	}
	return ftw.Flush()
}
