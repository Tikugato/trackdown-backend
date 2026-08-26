package catalogue

import "testing"

func TestABeatSaberMapLinksToBeatSaver(t *testing.T) {
	name, url := sourceFor(playable{beatSaver: "b3cf"})
	if name != "BeatSaver" {
		t.Errorf("source name = %q, want BeatSaver", name)
	}
	if url != "https://beatsaver.com/maps/b3cf" {
		t.Errorf("source url = %q, want the beatsaver map page", url)
	}
}

func TestATrackWithNoBeatSaverIDGetsNoLink(t *testing.T) {
	name, url := sourceFor(playable{})
	if name != "" || url != "" {
		t.Errorf("source = %q %q, want nothing so the breather shows no dead link", name, url)
	}
}
