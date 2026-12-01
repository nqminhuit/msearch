package robots

// FetchDisposition describes how to handle a completed /robots.txt attempt.
// No disposition grants the separate permission to access a source.
type FetchDisposition uint8

const (
	// FetchPostpone covers errors, incomplete responses, and unexpected statuses.
	FetchPostpone FetchDisposition = iota
	// FetchParsePolicy requires a successful Parse before using the response.
	FetchParsePolicy
	// FetchMissing indicates no published policy. Require source permission.
	FetchMissing
	// FetchPauseReview calls for manual review, not automatic retry of content.
	FetchPauseReview
	// FetchRetainCached retains only a caller-validated policy on a 304.
	FetchRetainCached
)

// ClassifyFetch classifies the final robots fetch response without doing I/O.
// fetchErr must include any transport, validation or body read failure.
// validCachedPolicy may be true only if a conditional request was made and
// the caller verifies the correct cache entry's identity, validity and reuse
// eligibility. Without conditional support, pass false.
func ClassifyFetch(statusCode int, fetchErr error, validCachedPolicy bool) FetchDisposition {
	if fetchErr != nil {
		return FetchPostpone
	}
	switch statusCode {
	case 200:
		return FetchParsePolicy
	case 304:
		if validCachedPolicy {
			return FetchRetainCached
		}
	case 401, 403:
		return FetchPauseReview
	case 404, 410:
		return FetchMissing
	}
	return FetchPostpone
}
