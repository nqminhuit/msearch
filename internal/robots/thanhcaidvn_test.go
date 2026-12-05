package robots_test

import (
	"testing"
	"time"
)

func TestThanhcaRobotsForMSearch(t *testing.T) {
	p := parse(t, fixture(t, "thanhcaidvn-robots.txt"), "msearch")
	checkTargets(t, p, []string{"/bai-hat/chua-chan-nuoi-toi-x"}, true)
	checkTargets(t, p, []string{"/api/x", "/admin/x"}, false)
	if got := p.CrawlDelay(); got != 2*time.Second {
		t.Errorf("CrawlDelay = %v; want 2s", got)
	}
}
