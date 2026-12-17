package analysis

import (
	"strings"
	"unicode"
)

type charClass uint8

const (
	classSep charClass = iota
	classPersian
	classLatinNum
)

// Tokenize splits normalized text into terms.
// Punctuation, whitespace, and ZWNJ (U+200C) act as token delimiters.
// Script boundaries between Persian letters and Latin/numeric sequences are
// also split automatically (e.g., an attached Persian word and model number
// become two separate tokens).
func Tokenize(text string) []string {
	var tokens []string
	var buf strings.Builder
	prevClass := classSep

	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, buf.String())
			buf.Reset()
		}
	}

	for _, r := range text {
		cls := classifyRune(r)
		if cls == classSep {
			flush()
			prevClass = classSep
			continue
		}

		// Start a new token when switching between Persian and Latin/numeric runs.
		if prevClass != classSep && prevClass != cls {
			flush()
		}

		buf.WriteRune(r)
		prevClass = cls
	}

	flush()
	return tokens
}

func classifyRune(r rune) charClass {
	if r == '\u200c' { // Zero-width non-joiner (ZWNJ)
		return classSep
	}
	if unicode.IsLetter(r) {
		if unicode.Is(unicode.Arabic, r) {
			return classPersian
		}
		return classLatinNum
	}
	if unicode.IsDigit(r) {
		return classLatinNum
	}
	return classSep
}
