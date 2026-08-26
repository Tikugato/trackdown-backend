package lobby

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	mathrand "math/rand/v2"
)

const (
	seedAlphabet = "abcdefghijkmnpqrstuvwxyz23456789"
	seedLength   = 12
)

func NewSeed() string {
	raw := make([]byte, seedLength)
	if _, err := rand.Read(raw); err != nil {
		return "fallbackseed"
	}
	for i, b := range raw {
		raw[i] = seedAlphabet[int(b)%len(seedAlphabet)]
	}
	return string(raw)
}

func RNGFor(seed string) *mathrand.Rand {
	sum := sha256.Sum256([]byte(seed))
	return mathrand.New(mathrand.NewPCG(
		binary.BigEndian.Uint64(sum[0:8]),
		binary.BigEndian.Uint64(sum[8:16]),
	))
}
