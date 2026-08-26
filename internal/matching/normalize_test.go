package matching

import "testing"

func TestNormalizeStylizedLatin(t *testing.T) {
	cases := map[string]string{
		"⨍iиorzᾶ":        "finorza",
		"UmbЯal":         "umbral",
		"M◇◇nlit":        "moonlit",
		"Fallen. ∀NGEL":  "fallen angel",
		"PARALLEL★PRISM": "parallel prism",
		"glitter ✩‧₊˚":   "glitter",
	}
	for input, want := range cases {
		if got := Normalize(input); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestNormalizeCreditLines(t *testing.T) {
	cases := map[string]string{
		"Tranch & Mayple":                  "tranch mayple",
		"Alok, Ella Eyre & Kenny Dope":     "alok ella eyre kenny dope",
		"De Rookworst Ridders feat. D'ort": "de rookworst ridders feat d ort",
		"adaptor vs. Morimori Atsushi":     "adaptor vs morimori atsushi",
		"MYUKKE.":                          "myukke",
		"P*Light":                          "p light",
	}
	for input, want := range cases {
		if got := Normalize(input); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestNormalizeDropsLeadingArticle(t *testing.T) {
	cases := map[string]string{
		"The Plot In You":        "plot in you",
		"A Cruel Angel's Thesis": "cruel angel s thesis",
		"An Ordinary Day":        "ordinary day",
		"The":                    "the",
		"Theory":                 "theory",
	}
	for input, want := range cases {
		if got := Normalize(input); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestNormalizeKeepsSymbolOnlyNamesDistinct(t *testing.T) {
	for _, input := range []string{"★★★", "!!!", "♪"} {
		if got := Normalize(input); got == "" {
			t.Errorf("Normalize(%q) returned empty, which would collide with every other symbol-only name", input)
		}
	}
	if got := Normalize("   "); got != "" {
		t.Errorf("Normalize of blank = %q, want empty", got)
	}
}

func TestNormalizeIsIdempotent(t *testing.T) {
	for _, input := range []string{"⨍iиorzᾶ", "The Plot In You", "Halfway (>∀<)", "Συζυγία (Syzygía)"} {
		once := Normalize(input)
		if twice := Normalize(once); twice != once {
			t.Errorf("Normalize(%q) not idempotent: %q then %q", input, once, twice)
		}
	}
}
