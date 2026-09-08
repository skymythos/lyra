package securetoken

import (
	"crypto/sha256"
	"crypto/subtle"
	"strings"
)

func AuthorizationToken(headerValue string) string {
	fields := strings.Fields(strings.TrimSpace(headerValue))
	if len(fields) == 0 {
		return ""
	}
	if len(fields) == 1 {
		return fields[0]
	}
	if strings.EqualFold(fields[0], "Bearer") {
		return fields[1]
	}
	return ""
}

func ConstantTimeEqual(candidate, expected string) bool {
	expected = strings.TrimSpace(expected)
	candidate = strings.TrimSpace(candidate)
	if expected == "" || candidate == "" {
		return false
	}
	candidateHash := sha256.Sum256([]byte(candidate))
	expectedHash := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(candidateHash[:], expectedHash[:]) == 1
}

func AuthorizationHeaderMatches(headerValue, expected string) bool {
	return ConstantTimeEqual(AuthorizationToken(headerValue), expected)
}
