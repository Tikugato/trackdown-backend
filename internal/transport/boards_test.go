package transport

import (
	"net/url"
	"slices"
	"testing"
)

func TestParseFilterTypesSettingValuesLikeTheyAreStored(t *testing.T) {
	filter, err := parseFilter(url.Values{
		"mode":          {"race"},
		"guess_time_ms": {"30000"},
		"hints_enabled": {"false"},
		"pools":         {"01a032fc-dc74-728c-901a-bf045776fa2a"},
		"limit":         {"10"},
	})
	if err != nil {
		t.Fatalf("parseFilter: %v", err)
	}
	want := `{"guess_time_ms":30000,"hints_enabled":false,"mode":"race"}`
	if got := string(filter.Settings); got != want {
		t.Errorf("settings filter = %s, want %s", got, want)
	}
	if len(filter.PoolIDs) != 1 {
		t.Errorf("pools = %v, want the one id and never a settings key", filter.PoolIDs)
	}
}

func TestParseFilterLeavesSettingsAloneWhenNothingIsAsked(t *testing.T) {
	filter, err := parseFilter(url.Values{"time": {"week"}, "search": {"  cam  "}})
	if err != nil {
		t.Fatalf("parseFilter: %v", err)
	}
	if filter.Settings != nil {
		t.Errorf("settings filter = %s, want none", filter.Settings)
	}
	if filter.Since != "week" || filter.Search != "cam" {
		t.Errorf("since = %q search = %q", filter.Since, filter.Search)
	}
	if filter.HintKinds != nil {
		t.Errorf("hint filter = %v, want any", filter.HintKinds)
	}
}

func TestParseFilterHints(t *testing.T) {
	cases := map[string][]string{
		"any":            nil,
		"none":           {},
		"cover, bpm,bpm": {"bpm", "cover"},
	}
	for raw, want := range cases {
		filter, err := parseFilter(url.Values{"hints": {raw}})
		if err != nil {
			t.Fatalf("parseFilter(%q): %v", raw, err)
		}
		if (filter.HintKinds == nil) != (want == nil) || !slices.Equal(filter.HintKinds, want) {
			t.Errorf("hints=%q parsed to %#v, want %#v", raw, filter.HintKinds, want)
		}
	}
}

func TestParseFilterRejectsGarbage(t *testing.T) {
	for name, query := range map[string]url.Values{
		"window": {"time": {"yesterday"}},
		"pool":   {"pools": {"not-an-id"}},
		"song":   {"song": {"nope"}},
	} {
		if _, err := parseFilter(query); err == nil {
			t.Errorf("%s: garbage was accepted", name)
		}
	}
}

func TestParseFilterNormalizesPoolFiltersLikeAGameStoresThem(t *testing.T) {
	filter, err := parseFilter(url.Values{
		"filters": {`{"01a032fc-dc74-728c-901a-bf045776fa2a":{"categories":["Tech","tech"],"mappers":{"show":["  Joetastic "]},"artists":{}}}`},
	})
	if err != nil {
		t.Fatalf("parseFilter: %v", err)
	}
	want := `{"filters":{"01a032fc-dc74-728c-901a-bf045776fa2a":{"categories":["tech"],"mappers":{"show":["joetastic"]},"artists":{}}}}`
	if got := string(filter.Settings); got != want {
		t.Errorf("settings filter = %s, want %s", got, want)
	}
}

func TestParseFilterDropsEmptyPoolFilters(t *testing.T) {
	filter, err := parseFilter(url.Values{
		"filters": {`{"01a032fc-dc74-728c-901a-bf045776fa2a":{"mappers":{},"artists":{}}}`},
	})
	if err != nil {
		t.Fatalf("parseFilter: %v", err)
	}
	if filter.Settings != nil {
		t.Errorf("settings filter = %s, want none", filter.Settings)
	}
}
