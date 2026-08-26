package matching

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var homoglyphs = map[rune]rune{
	'⨍': 'f',
	'∀': 'a',
	'◇': 'o',
	'◆': 'o',
	'и': 'n',
	'И': 'n',
	'я': 'r',
	'Я': 'r',
	'ᾶ': 'a',
	'μ': 'u',
	'Ξ': 'e',
	'Ω': 'o',
}

func Normalize(value string) string {
	words := words(norm.NFKD.String(foldHomoglyphs(value)))
	if len(words) == 0 {
		return strings.ToLower(strings.Join(strings.Fields(value), " "))
	}
	return strings.Join(dropLeadingArticle(words), " ")
}

func foldHomoglyphs(value string) string {
	return strings.Map(func(r rune) rune {
		if folded, ok := homoglyphs[r]; ok {
			return folded
		}
		return r
	}, value)
}

func words(value string) []string {
	var collected []string
	var current strings.Builder
	flush := func() {
		if current.Len() > 0 {
			collected = append(collected, current.String())
			current.Reset()
		}
	}
	for _, r := range value {
		switch {
		case unicode.Is(unicode.Mn, r), unicode.Is(unicode.Cf, r):
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			current.WriteRune(unicode.ToLower(r))
		default:
			flush()
		}
	}
	flush()
	return collected
}

func dropLeadingArticle(words []string) []string {
	if len(words) < 2 {
		return words
	}
	switch words[0] {
	case "the", "a", "an":
		return words[1:]
	}
	return words
}

func stripMarks(value string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(value) {
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
