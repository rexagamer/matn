package analysis

// DefaultStopwords returns the built-in set of high-frequency Persian and
// English stop words. Common Persian prefixes and suffixes split around ZWNJ
// (such as plural and verb markers) are included so spaced and half-spaced
// forms collapse to the same base token.
func DefaultStopwords() map[string]struct{} {
	words := []string{
		// Persian stop words and detached affixes.
		"و", "در", "به", "از", "که", "این", "را", "با", "است", "برای",
		"ان", "یک", "تا", "بر", "هم", "یا", "اما", "اگر", "هر", "چه",
		"شد", "شده", "شود", "بود", "باشد", "کرد", "کرده", "کند", "دارد",
		"می", "ها", "های", "هایی", "هایش", "هایم", "هایت", "تر", "ترین",
		"ام", "ات", "اش", "ای", "خود", "نیز", "پس", "چون", "زیرا", "ولی",
		"بی", "روی", "زیر", "بین", "پیش", "بعد", "دیگر", "همه", "فقط",

		// English stop words.
		"a", "an", "the", "and", "or", "but", "in", "on", "at", "to",
		"for", "of", "with", "by", "is", "are", "was", "were", "be",
		"this", "that", "it", "as", "from",
	}

	set := make(map[string]struct{}, len(words))
	for _, w := range words {
		set[w] = struct{}{}
	}
	return set
}
