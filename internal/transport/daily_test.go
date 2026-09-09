package transport

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tikugato/trackdown-backend/internal/daily"
	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

type fakeDaily struct {
	attempts map[string]db.Attempt
}

func (f *fakeDaily) challenge() daily.Challenge {
	tracks, _ := fakePicker{}.Pick(context.Background(), nil, 1, "")
	return daily.Challenge{ID: "challenge-1", PoolID: "pool-1", Date: "2026-08-26", Offset: 30 * time.Second, Track: tracks[0]}
}

func (f *fakeDaily) view(playerID string) daily.View {
	if f.attempts == nil {
		f.attempts = map[string]db.Attempt{}
	}
	attempt, ok := f.attempts[playerID]
	if !ok {
		attempt = db.Attempt{ChallengeID: "challenge-1", PlayerID: playerID, Guesses: []string{}, Hints: []string{}}
	}
	return daily.View{Challenge: f.challenge(), Attempt: attempt}
}

func (f *fakeDaily) State(_ context.Context, player lobby.Player, _ string) (daily.View, error) {
	return f.view(player.ID), nil
}

func (f *fakeDaily) Guess(_ context.Context, player lobby.Player, _, text string) (daily.View, error) {
	view := f.view(player.ID)
	if strings.EqualFold(text, "song 1") {
		now := time.Now()
		view.Attempt.Solved, view.Attempt.CompletedAt, view.Verdict = true, &now, "hit"
	} else {
		view.Attempt.Step++
		view.Verdict = "no_match"
	}
	f.attempts[player.ID] = view.Attempt
	return view, nil
}

func (f *fakeDaily) Skip(_ context.Context, player lobby.Player, _ string) (daily.View, error) {
	view := f.view(player.ID)
	view.Attempt.Step++
	f.attempts[player.ID] = view.Attempt
	return view, nil
}

func (f *fakeDaily) Hint(_ context.Context, player lobby.Player, _, kind string) (daily.View, error) {
	view := f.view(player.ID)
	view.Attempt.Hints = append(view.Attempt.Hints, kind)
	f.attempts[player.ID] = view.Attempt
	return view, nil
}

func (f *fakeDaily) MediaFor(_ context.Context, challengeID, item, playerID string) (lobby.RoundMedia, error) {
	view := f.view(playerID)
	if challengeID != "challenge-1" || item != "0" && item != "1" || item == "1" && view.ClipIndex() < 1 {
		return lobby.RoundMedia{}, daily.ErrUnknownChallenge
	}
	return lobby.RoundMedia{Source: view.Challenge.Track.Source, AudioHash: view.Challenge.Track.AudioHash, Offset: view.Challenge.Offset, Length: daily.Ladder[0]}, nil
}

func newDailyHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessFor(t, fakeMembers{player: member()}, nil, &fakeDaily{})
}

func TestDailyPlaysOverTheSocketAndServesOnlyTheReachedClip(t *testing.T) {
	h := newDailyHarness(t)
	player := h.dial(t)
	player.hello("Solo")

	player.send(TypeDaily, DailyData{PoolID: "pool-1"})
	state := decode[DailyStateData](t, player.await(EventDailyState))
	if state.Step != 0 || state.Done || state.ClipLengthMS != 100 || len(state.LadderMS) != len(daily.Ladder) {
		t.Fatalf("fresh state = %+v", state)
	}
	if state.Track != nil || strings.Contains(state.ClipURL, "song") {
		t.Error("the fresh state leaks the answer")
	}
	if status, body := fetchClip(t, h, state.ClipURL); status != http.StatusOK || !strings.HasPrefix(string(body), "OggS") {
		t.Errorf("clip returned %d %q", status, body)
	}

	player.send(TypeDailyGuess, DailyData{PoolID: "pool-1", Text: "wrong"})
	missed := decode[DailyStateData](t, player.await(EventDailyState))
	if missed.Verdict != "no_match" || missed.Step != 1 || missed.ClipLengthMS != 500 {
		t.Errorf("after a miss = %+v", missed)
	}
	if status, _ := fetchClip(t, h, state.ClipURL); status != http.StatusOK {
		t.Error("earlier clips should stay playable")
	}

	player.send(TypeDailyGuess, DailyData{PoolID: "pool-1", Text: "song 1"})
	solved := decode[DailyStateData](t, player.await(EventDailyState))
	if !solved.Done || !solved.Solved || solved.Track == nil || solved.Track.Title != "song 1" {
		t.Errorf("solved state = %+v", solved)
	}
}

func TestGuestsCannotPlayTheDaily(t *testing.T) {
	h := newHarnessWithDaily(t, &fakeDaily{})
	guest := h.dial(t)
	if welcome := guest.hello("Freeloader"); welcome.Account != "guest" {
		t.Fatalf("account = %q, want guest", welcome.Account)
	}
	guest.send(TypeDaily, DailyData{PoolID: "pool-1"})
	rejected := decode[ErrorData](t, guest.await(EventError))
	if !strings.Contains(rejected.Message, "Discord") {
		t.Errorf("guest daily rejection = %q, want a Discord login prompt", rejected.Message)
	}
}

func TestDailyClipIsScopedToThePlayerWhoReachedIt(t *testing.T) {
	h := newDailyHarness(t)
	player := h.dial(t)
	player.hello("Solo")
	player.send(TypeDailySkip, DailyData{PoolID: "pool-1"})
	skipped := decode[DailyStateData](t, player.await(EventDailyState))
	if skipped.Step != 1 {
		t.Fatalf("skip did not advance: %+v", skipped)
	}
	stranger := h.clips.Mint(RealmDaily, "challenge-1", "1", "someone-else")
	if status, _ := fetchClip(t, h, "/clip/"+stranger); status != http.StatusNotFound {
		t.Errorf("a token for a player who never reached the step returned %d, want 404", status)
	}
}

func TestParseFilterWithin(t *testing.T) {
	filter, err := parseFilter(url.Values{"within": {"500"}})
	if err != nil || filter.WithinMS != 500 {
		t.Errorf("within=500 parsed to %d, %v", filter.WithinMS, err)
	}
	if _, err := parseFilter(url.Values{"within": {"soon"}}); err == nil {
		t.Error("garbage within was accepted")
	}
}

func TestFriendsFilterNeedsAMember(t *testing.T) {
	request, _ := http.NewRequest(http.MethodGet, "/leaderboards?friends=1", nil)
	if _, err := friendsFilter(request, Deps{}, db.BoardFilter{}); err != errNoMember {
		t.Errorf("no members source gave %v, want errNoMember", err)
	}
	member := fakeMembers{player: lobby.Player{ID: "member-1", Name: "Member"}}
	filter, err := friendsFilter(request, Deps{Members: member}, db.BoardFilter{})
	if err != nil || filter.FriendsOf != "member-1" {
		t.Errorf("member filter = %+v, %v", filter, err)
	}
	plain, _ := http.NewRequest(http.MethodGet, "/leaderboards", nil)
	filter, err = friendsFilter(plain, Deps{}, db.BoardFilter{})
	if err != nil || filter.FriendsOf != "" {
		t.Errorf("unfiltered request = %+v, %v", filter, err)
	}
}

func TestDailyHistoryIsForSignedInMembersOnly(t *testing.T) {
	request, _ := http.NewRequest(http.MethodGet, "/daily/history", nil)
	if _, err := requireMember(request, Deps{}); err != errNoMember {
		t.Errorf("no members source gave %v, want errNoMember", err)
	}
	guest := fakeMembers{player: lobby.Player{ID: "guest-1", Name: "Guest", IsGuest: true}}
	if _, err := requireMember(request, Deps{Members: guest}); err != errNoMember {
		t.Errorf("guest gave %v, want errNoMember", err)
	}
	member := fakeMembers{player: lobby.Player{ID: "member-1", Name: "Member"}}
	me, err := requireMember(request, Deps{Members: member})
	if err != nil || me.ID != "member-1" {
		t.Errorf("member = %+v, %v", me, err)
	}
}
