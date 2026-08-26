package matching

import "strings"

const (
	SourceTitle        = "title"
	SourceSubtitle     = "subtitle"
	SourceArtistTitle  = "artist_title"
	SourceRomanization = "romanization"
	SourceManual       = "manual"

	minAliasRunes = 2
)

var variantMarkers = []string{
	"nightcore", "remix", "edit", "mix", "flip", "bootleg", "vip",
	"extended", "ver", "version", "cut", "sped", "slowed", "cover", "instrumental",
}

type Song struct {
	Title    string
	Subtitle string
	Artist   string
	Manual   []string
}

type Alias struct {
	Value  string
	Source string
}

func Aliases(song Song) []Alias {
	collector := &aliasSet{seen: map[string]bool{}}
	collector.add(Normalize(song.Title), SourceTitle)
	collector.add(Normalize(withoutParenthetical(song.Title)), SourceTitle)
	collector.add(Transliterate(song.Title), SourceRomanization)
	collector.add(romanizationOf(song.Title), SourceRomanization)
	for _, side := range dashSides(song.Title) {
		collector.add(side, SourceArtistTitle)
	}
	if song.Subtitle != "" {
		collector.add(Normalize(song.Title+" "+song.Subtitle), SourceSubtitle)
	}
	for _, manual := range song.Manual {
		collector.add(Normalize(manual), SourceManual)
	}
	return collector.aliases
}

type aliasSet struct {
	aliases []Alias
	seen    map[string]bool
}

func (s *aliasSet) add(value, source string) {
	if len([]rune(value)) < minAliasRunes || s.seen[value] {
		return
	}
	s.seen[value] = true
	s.aliases = append(s.aliases, Alias{Value: value, Source: source})
}

func withoutParenthetical(title string) string {
	open := strings.Index(title, "(")
	if open < 0 {
		return title
	}
	return title[:open]
}

func parenthetical(title string) string {
	open := strings.Index(title, "(")
	closed := strings.LastIndex(title, ")")
	if open < 0 || closed < open {
		return ""
	}
	return title[open+1 : closed]
}

func romanizationOf(title string) string {
	if Transliterate(withoutParenthetical(title)) == "" {
		return ""
	}
	return Normalize(parenthetical(title))
}

func dashSides(title string) []string {
	before, after, found := strings.Cut(title, " - ")
	if !found {
		return nil
	}
	var sides []string
	for _, side := range []string{before, after} {
		normalized := Normalize(side)
		if normalized != "" && !isVariantMarker(normalized) {
			sides = append(sides, normalized)
		}
	}
	return sides
}

func isVariantMarker(normalized string) bool {
	for _, word := range strings.Fields(normalized) {
		for _, marker := range variantMarkers {
			if word == marker {
				return true
			}
		}
	}
	return false
}
