package api

import (
	"crypto/sha1" //nolint:gosec // the vendor buckets flags with SHA-1; this is not a security use
	"encoding/binary"

	"github.com/wondertwin-ai/wondertwin/twin-posthog/internal/store"
)

// longScale is the divisor the vendor uses to turn a 60-bit hash into a
// fraction (ph-br-006).
const longScale = 0xfffffffffffffff

// variantSalt is the salt added when a hash picks a multivariate variant, so
// variant choice is independent of the rollout choice (ph-br-006).
const variantSalt = "variant"

// flagHash is the vendor's flag bucketing hash, a value in [0, 1]: the first
// 8 bytes of SHA-1 of "<flag key>.<bucketing id><salt>" read big-endian,
// shifted right 4 bits, divided by 0xfffffffffffffff. Observed: 20 of 20
// distinct ids matched the prediction for a 50% flag and a 50/50 variant flag
// (ph-br-006); the vectors in bucketing_test.go come from the pinned SDK
// source.
func flagHash(key, bucketingID, salt string) float64 {
	digest := sha1.Sum([]byte(key + "." + bucketingID + salt)) //nolint:gosec // nosemgrep: go.lang.security.audit.crypto.use_of_weak_crypto.use-of-sha1 -- vendor bucketing hash, not a security use
	return float64(binary.BigEndian.Uint64(digest[:8])>>4) / longScale
}

// inRollout reports whether a bucketing id falls inside a rollout percentage.
// A nil percentage means 100%, as it does on the vendor. A condition matches
// when the hash is at or below percentage/100 (ph-br-006).
func inRollout(key, bucketingID string, percentage *float64) bool {
	if percentage == nil {
		return true
	}
	return flagHash(key, bucketingID, "") <= *percentage/100.0
}

// pickVariant chooses a multivariate variant by cumulative rollout over the
// variant-salted hash (ph-br-006). It returns false when the flag has no
// variants, or when the rollout percentages sum to less than 100 and the hash
// lands past them; the caller then treats the flag as a plain boolean.
func pickVariant(key, bucketingID string, variants []store.FlagVariant) (string, bool) {
	if len(variants) == 0 {
		return "", false
	}
	hash := flagHash(key, bucketingID, variantSalt)
	valueMin := 0.0
	for _, v := range variants {
		valueMax := valueMin + v.RolloutPercentage/100.0
		if hash >= valueMin && hash < valueMax {
			return v.Key, true
		}
		valueMin = valueMax
	}
	return "", false
}
