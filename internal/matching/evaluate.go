package matching

import "strings"

type Verdict int

const (
	NoMatch Verdict = iota
	NearMiss
	Hit
)

const minGuessRunes = 2

func (v Verdict) String() string {
	switch v {
	case Hit:
		return "hit"
	case NearMiss:
		return "near_miss"
	default:
		return "no_match"
	}
}

type Candidate struct {
	Aliases []string
	Artist  string
}

func Evaluate(guess string, candidate Candidate) Verdict {
	normalized := Normalize(guess)
	if len([]rune(normalized)) < minGuessRunes {
		return NoMatch
	}
	best := NoMatch
	for _, alias := range candidate.Aliases {
		switch compare(normalized, alias) {
		case Hit:
			return Hit
		case NearMiss:
			best = NearMiss
		}
	}
	if withArtist(normalized, candidate) {
		return Hit
	}
	return best
}

func compare(guess, alias string) Verdict {
	if guess == alias || despaced(guess) == despaced(alias) {
		return Hit
	}
	verdict := verdictFor(distance([]rune(guess), []rune(alias)), len([]rune(alias)))
	if verdict == Hit {
		return Hit
	}
	packed := verdictFor(distance([]rune(despaced(guess)), []rune(despaced(alias))), len([]rune(despaced(alias))))
	return max(verdict, packed)
}

func verdictFor(edits, aliasLength int) Verdict {
	switch {
	case edits <= aliasLength/8:
		return Hit
	case edits <= max(1, aliasLength/5):
		return NearMiss
	default:
		return NoMatch
	}
}

func withArtist(guess string, candidate Candidate) bool {
	if candidate.Artist == "" {
		return false
	}
	artist := Normalize(candidate.Artist)
	for _, alias := range candidate.Aliases {
		remainder := strings.TrimSpace(strings.Replace(guess, alias, "", 1))
		if remainder == guess || len([]rune(remainder)) < minAliasRunes {
			continue
		}
		if strings.Contains(artist, remainder) {
			return true
		}
	}
	return false
}
