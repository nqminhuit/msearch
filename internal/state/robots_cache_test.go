package state

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestRobotsCachePersistsAndKeepsOriginPolicySeparate(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	s := openTestStore(t, path)
	entry := RobotsCache{Origin: "https://offline.invalid:9443", UserAgent: "OfflineTest", FetchedAt: unixTime(100), ExpiresAt: unixTime(200),
		Body: []byte("User-agent: *\nDisallow: /fixture\n"), ETag: `"policy-v1"`, HTTPStatus: 200}
	if err := s.SaveRobots(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	check := func() {
		t.Helper()
		if got, err := s.ReadRobots(ctx, entry.Origin, entry.UserAgent); err != nil || !reflect.DeepEqual(got, entry) {
			t.Fatalf("read robots: %+v, %v; want %+v", got, err, entry)
		}
	}
	check()
	for _, key := range [][2]string{{"https://offline.invalid", entry.UserAgent}, {"http://offline.invalid:9443", entry.UserAgent}, {entry.Origin, "DifferentTest"}} {
		if _, err := s.ReadRobots(ctx, key[0], key[1]); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("cache identity %v: %v", key, err)
		}
	}
	bad := entry
	bad.Body = make([]byte, 512*1024+1)
	if err := s.SaveRobots(ctx, bad); err == nil {
		t.Fatal("stored an oversized robots policy")
	}
	check()
	entry.NextRetryAt = entry.ExpiresAt.Add(time.Hour)
	entry.FailureCount = 1
	entry.HTTPStatus = 429
	if err := s.SaveRobots(ctx, entry); err != nil {
		t.Fatal(err)
	}
	check()
}
