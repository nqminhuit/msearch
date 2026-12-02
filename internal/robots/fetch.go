package robots

type FetchDisposition uint8

const (
	FetchPostpone FetchDisposition = iota
	FetchParsePolicy
	FetchMissing
	FetchPauseReview
	FetchRetainCached
)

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
