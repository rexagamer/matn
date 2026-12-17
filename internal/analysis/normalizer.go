package analysis

import (
	"strings"
	"unicode"
)

// Normalize canonicalizes raw text for indexing and querying.
// It converts Arabic character variants to standard Persian forms, normalizes
// Persian and Arabic-Indic digits to ASCII digits, strips diacritics, kashida,
// and invisible formatting characters (while preserving ZWNJ for tokenization),
// and lowercases Latin letters.
func Normalize(text string) string {
	var b strings.Builder
	b.Grow(len(text))

	for _, r := range text {
		// Strip combining marks such as Arabic/Persian diacritics (harakat).
		if unicode.Is(unicode.Mn, r) {
			continue
		}

		// Strip kashida and invisible directional/control characters.
		// ZWNJ (U+200C) is intentionally preserved and handled during tokenization.
		switch r {
		case '\u0640', // Arabic tatweel (kashida)
			'\u200b', // Zero-width space
			'\u200e', // Left-to-right mark
			'\u200f', // Right-to-left mark
			'\ufeff': // Byte order mark (BOM)
			continue
		}

		// Canonicalize Arabic/Persian character variants and regional numerals.
		switch {
		case r == 'ي' || r == 'ى' || r == 'ئ' || r == 'ۍ' || r == 'ې':
			b.WriteRune('ی')
		case r == 'ك' || r == 'ڪ' || r == 'ګ' || r == 'ڬ' || r == 'ڭ' || r == 'ڮ':
			b.WriteRune('ک')
		case r == 'ة' || r == 'ۀ':
			b.WriteRune('ه')
		case r == 'أ' || r == 'إ' || r == 'آ' || r == 'ٱ':
			b.WriteRune('ا')
		case r == 'ؤ':
			b.WriteRune('و')
		case r >= '۰' && r <= '۹':
			b.WriteRune('0' + (r - '۰'))
		case r >= '٠' && r <= '٩':
			b.WriteRune('0' + (r - '٠'))
		default:
			b.WriteRune(unicode.ToLower(r))
		}
	}

	return b.String()
}
