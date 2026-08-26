package matching

import "testing"

func candidate(song Song) Candidate {
	values := make([]string, 0)
	for _, alias := range Aliases(song) {
		values = append(values, alias.Value)
	}
	return Candidate{Aliases: values, Artist: song.Artist}
}

func check(t *testing.T, guess string, song Song, want Verdict) {
	t.Helper()
	if got := Evaluate(guess, candidate(song)); got != want {
		t.Errorf("Evaluate(%q, %q) = %s, want %s", guess, song.Title, got, want)
	}
}

func checkNotHit(t *testing.T, guess string, song Song) {
	t.Helper()
	if got := Evaluate(guess, candidate(song)); got == Hit {
		t.Errorf("Evaluate(%q, %q) = hit, want anything but a win", guess, song.Title)
	}
}

func TestDocumentedFalsePositivesNeverWin(t *testing.T) {
	checkNotHit(t, "light", Song{Title: "Light It Up"})
	checkNotHit(t, "crab crab", Song{Title: "Crab Rave"})
	checkNotHit(t, "give give", Song{Title: "Never Gonna Give You Up"})
	checkNotHit(t, "slow", Song{Title: "Snow"})
	checkNotHit(t, "a", Song{Title: "残酷な天使のテーゼ"})
	checkNotHit(t, "x", Song{Title: "Судно"})
	checkNotHit(t, "never gonna what", Song{Title: "Never Gonna Give You Up"})
	checkNotHit(t, "light it up", Song{Title: "Light"})
}

func TestDocumentedFalseNegativesNowWin(t *testing.T) {
	check(t, "ghost", Song{Title: "Camellia - Ghost"}, Hit)
	check(t, "sudno", Song{Title: "Судно"}, Hit)
	check(t, "cruel angels thesis", Song{
		Title:  "Zankoku na Tenshi no These",
		Manual: []string{"Cruel Angel's Thesis"},
	}, Hit)
}

func TestSingleCharacterNeverMatchesAnything(t *testing.T) {
	for _, title := range []string{"I", "22", "Gee", "Snow", "Crab Rave", "Судно", "残酷な天使のテーゼ"} {
		for _, guess := range []string{"a", "x", "i", "1", "?", "ん"} {
			check(t, guess, Song{Title: title}, NoMatch)
		}
	}
}

func TestStylizedTitlesFromTheLivePool(t *testing.T) {
	check(t, "moonlit", Song{Title: "M◇◇nlit"}, Hit)
	check(t, "finorza", Song{Title: "⨍iиorzᾶ"}, Hit)
	check(t, "umbral", Song{Title: "UmbЯal"}, Hit)
	check(t, "incarnate", Song{Title: "INCAЯNATE"}, Hit)
	check(t, "aureole", Song{Title: "AμreoLe"}, Hit)
	check(t, "laurels", Song{Title: "LaμreLs"}, Hit)
	check(t, "ooparts", Song{Title: "ΩΩPARTS"}, Hit)
	check(t, "oo parts", Song{Title: "ΩΩPARTS"}, Hit)
	check(t, "parallel prism", Song{Title: "PARALLEL★PRISM"}, Hit)
	check(t, "glitter", Song{Title: "glitter ✩‧₊˚"}, Hit)
	check(t, "syzygia", Song{Title: "Συζυγία (Syzygía)"}, Hit)
	check(t, "black ray", Song{Title: "B L A C K - R A Y"}, Hit)
	check(t, "mobius", Song{Title: "Möbius"}, Hit)
	check(t, "nagalila", Song{Title: "NĀGALĪLĀ"}, Hit)
}

func TestVariantMarkersDoNotWinOnTheirOwn(t *testing.T) {
	nightcore := Song{Title: "Ievan Polkka - Nightcore"}
	checkNotHit(t, "nightcore", nightcore)
	check(t, "ievan polkka", nightcore, Hit)

	shortVer := Song{Title: "Bubblegum Bitch", Subtitle: "(Nightcore & Cut ver.)"}
	check(t, "bubblegum bitch", shortVer, Hit)
	checkNotHit(t, "nightcore", shortVer)
}

func TestParentheticalTitlesMatchWithAndWithoutIt(t *testing.T) {
	song := Song{Title: "You Spin Me Round (Like a Record)"}
	check(t, "you spin me round", song, Hit)
	check(t, "you spin me round like a record", song, Hit)
	checkNotHit(t, "like a record", song)
}

func TestArtistPlusTitleWins(t *testing.T) {
	song := Song{Title: "Ghost", Artist: "Camellia"}
	check(t, "ghost", song, Hit)
	check(t, "camellia ghost", song, Hit)
	checkNotHit(t, "camellia", song)
	checkNotHit(t, "kobaryo ghost", Song{Title: "Ghost", Artist: "Camellia"})
}

func TestTyposScaleWithTitleLength(t *testing.T) {
	check(t, "snow", Song{Title: "Snow"}, Hit)
	check(t, "slow", Song{Title: "Snow"}, NearMiss)

	long := Song{Title: "Blackmagik Blazing"}
	check(t, "blackmagik blazing", long, Hit)
	check(t, "blackmagic blazing", long, Hit)
	check(t, "blakmagic blazin", long, NearMiss)
	check(t, "completely different", long, NoMatch)
}

func TestExactTitlesFromTheSpikeCorpusAlwaysWin(t *testing.T) {
	corpus := []Song{
		{Title: "Arcahv", Artist: "Feryquitous"},
		{Title: "Bubblegum Bitch", Subtitle: "(Nightcore & Cut ver.)", Artist: "MARINA"},
		{Title: "Feel so Good", Artist: "Jayden Flux"},
		{Title: "Family Guy Main Title", Subtitle: "(From \"Family Guy\")", Artist: "Cast - Family Guy"},
		{Title: "Gram's Solo Serene Requiem, \"The Abyss\"", Artist: "Gram"},
		{Title: "That's Why I Gave Up on Music", Artist: "Yorushika"},
		{Title: "Bangin' Burst", Artist: "Camellia"},
		{Title: "World-Line", Subtitle: "(TV Size)", Artist: "Asami Imai"},
		{Title: "B.B.K.K.B.K.K.", Artist: "nora2r"},
		{Title: "Halfway (>∀<)", Artist: "Blacklolita"},
	}
	for _, song := range corpus {
		check(t, song.Title, song, Hit)
	}
}

func TestArtistRuleIgnoresTinyRemainders(t *testing.T) {
	song := Song{Title: "Ghost", Artist: "Camellia"}
	checkNotHit(t, "z ghost", song)
	check(t, "cam ghost", song, Hit)
	check(t, "a ghost", song, Hit)
}
