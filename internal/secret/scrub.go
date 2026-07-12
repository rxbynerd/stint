// Package secret makes credential leakage into logs and errors
// structurally impossible: every output path routes through Scrub, and
// the slog handler wrapper scrubs records before any backend sees them.
// The pattern follows chiron's internal/secret.
package secret

import (
	"math"
	"regexp"
	"strings"
)

// Credential patterns, applied in order: header and bearer forms first
// (their values would otherwise be half-eaten by the narrower patterns),
// then known key shapes, then the high-entropy backstop. The backstop is
// deliberately biased towards scrubbing — redacting an innocent token is
// an annoyance, leaking a key is unrecoverable.
var (
	// x-api-key header or assignment, however quoted (Anthropic's
	// admin key transits this header).
	reAPIKeyHeader = regexp.MustCompile(`(?i)(x-api-key\b['"]?\s*[:=]\s*['"]?)[A-Za-z0-9._~+/=-]+`)

	// RFC 6750 bearer credentials (OpenAI and OpenRouter keys transit
	// Authorization headers).
	reBearer = regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._~+/-]+=*`)

	// The sk- key family: sk-ant-admin01-… (Anthropic admin),
	// sk-ant-api03-… (Anthropic), sk-admin-… and sk-proj-… (OpenAI),
	// sk-or-v1-… (OpenRouter), and bare legacy sk-… keys.
	reSKKey = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{10,}`)

	// Cerebras keys.
	reCSKKey = regexp.MustCompile(`\bcsk-[A-Za-z0-9_-]{10,}`)

	// AWS access key ids. The paired secret access key has no
	// distinguishing prefix and is caught by the entropy backstop.
	reAWSKeyID = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)

	// JSON Web Tokens (Azure bearer material outside a header).
	reJWT = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)

	// Candidate runs for the high-entropy backstop.
	reCandidate = regexp.MustCompile(`[A-Za-z0-9+/_=-]{32,}`)
)

// Scrub replaces credential-shaped substrings with redaction markers.
// It is the single scrubbing primitive: the slog handler wrapper and
// the CLI's error path both route through it, so a key cannot transit
// logs or stderr.
func Scrub(s string) string {
	s = reAPIKeyHeader.ReplaceAllString(s, "${1}[REDACTED:x-api-key]")
	s = reBearer.ReplaceAllString(s, "${1}[REDACTED:bearer-token]")
	s = reSKKey.ReplaceAllString(s, "[REDACTED:sk-key]")
	s = reCSKKey.ReplaceAllString(s, "[REDACTED:csk-key]")
	s = reAWSKeyID.ReplaceAllString(s, "[REDACTED:aws-key-id]")
	s = reJWT.ReplaceAllString(s, "[REDACTED:jwt]")
	s = reCandidate.ReplaceAllStringFunc(s, func(tok string) string {
		if highEntropy(tok) {
			return "[REDACTED:high-entropy]"
		}
		return tok
	})
	return s
}

// highEntropy reports whether tok looks like a machine-generated
// credential rather than prose or an identifier. Two shapes qualify:
// long hexadecimal runs containing digits, and mixed-case runs with
// digits whose Shannon entropy is at or above 4.0 bits per character —
// camelCase identifiers fail the digit requirement, English prose fails
// the entropy bar, random base64-ish key material clears both.
func highEntropy(tok string) bool {
	var digits, upper, lower int
	hexish, base64ish := true, true
	for _, r := range tok {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r >= 'A' && r <= 'Z':
			upper++
		case r >= 'a' && r <= 'z':
			lower++
		}
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			hexish = false
		}
		if !strings.ContainsRune("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ+/", r) {
			base64ish = false
		}
	}
	if hexish && len(tok) >= 40 && digits >= 4 {
		return true
	}
	// AWS secret access keys are exactly 40 base64 characters and may
	// carry as little as one digit, under the general bar below.
	if base64ish && len(tok) == 40 && digits >= 1 && upper >= 1 && lower >= 1 {
		return true
	}
	return digits >= 2 && upper >= 1 && lower >= 1 && shannon(tok) >= 4.0
}

// shannon computes the sample Shannon entropy of s in bits per character.
func shannon(s string) float64 {
	freq := make(map[rune]int)
	var n float64
	for _, r := range s {
		freq[r]++
		n++
	}
	var h float64
	for _, c := range freq {
		p := float64(c) / n
		h -= p * math.Log2(p)
	}
	return h
}
