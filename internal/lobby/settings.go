package lobby

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

const maxIntermissionMS = 30000

type Settings struct {
	Mode             Mode                  `json:"mode"`
	GuessTimeMS      int                   `json:"guess_time_ms"`
	ClipLengthMS     int                   `json:"clip_length_ms"`
	PointsToWin      int                   `json:"points_to_win"`
	MaxRounds        int                   `json:"max_rounds"`
	IntermissionMS   int                   `json:"intermission_ms"`
	HintsEnabled     bool                  `json:"hints_enabled"`
	MaskEnabled      bool                  `json:"mask_enabled"`
	AllowReplay      bool                  `json:"allow_replay"`
	AllowSuggestions bool                  `json:"allow_suggestions"`
	PoolIDs          []string              `json:"pools"`
	Filters          map[string]PoolFilter `json:"filters,omitempty"`
}

func SettingKeys() []string {
	shape := reflect.TypeFor[Settings]()
	keys := make([]string, 0, shape.NumField())
	for i := range shape.NumField() {
		key, _, _ := strings.Cut(shape.Field(i).Tag.Get("json"), ",")
		keys = append(keys, key)
	}
	return keys
}

func (s Settings) GuessTime() time.Duration {
	return time.Duration(s.GuessTimeMS) * time.Millisecond
}

func (s Settings) ClipLength() time.Duration {
	return time.Duration(s.ClipLengthMS) * time.Millisecond
}

func (s Settings) Intermission() time.Duration {
	return time.Duration(s.IntermissionMS) * time.Millisecond
}

func (s Settings) Normalized() Settings {
	s.PoolIDs = slices.Compact(slices.Sorted(slices.Values(s.PoolIDs)))
	s.Filters = normalizedFilters(s.Filters, s.PoolIDs)
	return s
}

func (s Settings) Validate() error {
	var problems []string
	if s.Mode != Bolt && s.Mode != Race {
		problems = append(problems, fmt.Sprintf("mode must be %s or %s", Bolt, Race))
	}
	for _, check := range []struct {
		name  string
		value int
	}{
		{"guess_time_ms", s.GuessTimeMS},
		{"clip_length_ms", s.ClipLengthMS},
		{"points_to_win", s.PointsToWin},
		{"max_rounds", s.MaxRounds},
	} {
		if check.value <= 0 {
			problems = append(problems, check.name+" must be greater than zero")
		}
	}
	if s.IntermissionMS < 0 || s.IntermissionMS > maxIntermissionMS {
		problems = append(problems, fmt.Sprintf("intermission_ms must be between 0 and %d", maxIntermissionMS))
	}
	if s.ClipLengthMS > s.GuessTimeMS {
		problems = append(problems, "clip_length_ms cannot exceed guess_time_ms")
	}
	if len(s.PoolIDs) == 0 {
		problems = append(problems, "at least one pool is required")
	}
	for _, filter := range s.Filters {
		problems = append(problems, filter.validate()...)
	}
	if len(problems) > 0 {
		return fmt.Errorf("invalid settings: %s", strings.Join(problems, "; "))
	}
	return nil
}

func (s Settings) Hash() string {
	canonical, err := json.Marshal(s.Normalized())
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}
