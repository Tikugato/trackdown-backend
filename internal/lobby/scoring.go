package lobby

import "math"

type Mode string

const (
	Bolt Mode = "bolt"
	Race Mode = "race"
)

const (
	minimumSpeed = 0.40
	speedRange   = 0.60
	spamStep     = 0.05
	minimumSpam  = 0.50
	placeStep    = 0.10
	minimumPlace = 0.60
	racePoints   = 100
)

func award(mode Mode, elapsed, limit float64, wrongGuesses, place int) int {
	if mode == Bolt {
		return 1
	}
	return int(math.Round(racePoints * speedFactor(elapsed, limit) * spamFactor(wrongGuesses) * placeFactor(place)))
}

func placeFactor(place int) float64 {
	return math.Max(minimumPlace, 1-placeStep*float64(place-1))
}

func speedFactor(elapsed, limit float64) float64 {
	if limit <= 0 {
		return minimumSpeed + speedRange
	}
	remaining := 1 - elapsed/limit
	return minimumSpeed + speedRange*math.Min(1, math.Max(0, remaining))
}

func spamFactor(wrongGuesses int) float64 {
	return math.Max(minimumSpam, 1-spamStep*float64(wrongGuesses))
}
