package utils

import (
	"crypto/rand"
	"errors"
	"math/big"
)

const Alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// DefaultCodeLength is the length of an auto-generated short code.
const DefaultCodeLength = 7

// GenerateShortCode returns a random base62 code of the given length, drawn
// uniformly from Alphabet using a cryptographically secure source. Random
// (rather than sequential) codes keep short URLs non-enumerable.
func GenerateShortCode(length int) (string, error) {
	if length <= 0 {
		return "", errors.New("code length must be positive")
	}
	max := big.NewInt(int64(len(Alphabet)))
	b := make([]byte, length)
	for i := range b {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = Alphabet[n.Int64()]
	}
	return string(b), nil
}
