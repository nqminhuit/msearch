package robots_test

import (
	"context"
	"fmt"
	"io"
	"testing"

	"msearch/internal/robots"
)

func TestClassifyFetch(t *testing.T) {
	for _, tc := range []struct {
		code   int
		err    error
		cached bool
		want   robots.FetchDisposition
	}{
		{200, nil, false, robots.FetchParsePolicy},
		{200, nil, true, robots.FetchParsePolicy},
		{304, nil, false, robots.FetchPostpone},
		{304, nil, true, robots.FetchRetainCached},
		{404, nil, false, robots.FetchMissing},
		{410, nil, false, robots.FetchMissing},
		{401, nil, false, robots.FetchPauseReview},
		{403, nil, false, robots.FetchPauseReview},
		{429, nil, true, robots.FetchPostpone},
		{500, nil, true, robots.FetchPostpone},
		{503, nil, false, robots.FetchPostpone},
		{0, context.DeadlineExceeded, false, robots.FetchPostpone},
		{200, io.ErrUnexpectedEOF, true, robots.FetchPostpone},
		{304, io.ErrUnexpectedEOF, true, robots.FetchPostpone},
		{410, context.Canceled, false, robots.FetchPostpone},
		{204, nil, false, robots.FetchPostpone},
		{206, nil, false, robots.FetchPostpone},
		{302, nil, false, robots.FetchPostpone},
		{400, nil, false, robots.FetchPostpone},
		{451, nil, false, robots.FetchPostpone},
		{0, nil, false, robots.FetchPostpone},
	} {
		t.Run(fmt.Sprintf("%d/%v/cached=%t", tc.code, tc.err, tc.cached), func(t *testing.T) {
			if got := robots.ClassifyFetch(tc.code, tc.err, tc.cached); got != tc.want {
				t.Errorf("disposition = %d, want %d", got, tc.want)
			}
		})
	}
}
