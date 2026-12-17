package handler

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"xsi/conf"
	"xsi/internal/queue"
	"xsi/models"
	"xsi/repo"
)

func TestCanonicalCallerIP(t *testing.T) {
	for raw, want := range map[string]string{
		"203.0.113.7":              "203.0.113.7",
		" 203.0.113.7 ":            "203.0.113.7",
		"::ffff:203.0.113.7":       "203.0.113.7",
		"2001:db8:1:2:aaaa::1":     "2001:db8:1:2::/64",
		"2001:db8:1:2:bbbb::2":     "2001:db8:1:2::/64",
		"2001:db8:1:3::1":          "2001:db8:1:3::/64",
		"fe80::1%eth0":             "fe80::/64",
		"127.0.0.1":                "127.0.0.1",
		"not an address":           "",
		"":                         "",
		"203.0.113.7:443":          "",
		"2001:db8::1, 203.0.113.7": "",
	} {
		got, ok := canonicalCallerIP(raw)
		if got != want || ok != (want != "") {
			t.Errorf("canonicalCallerIP(%q) = %q, %v; want %q", raw, got, ok, want)
		}
	}
}

func TestCanonicalCallerAgent(t *testing.T) {
	long := strings.Repeat("a", callerAgentMaxBytes-1) + "é"
	for raw, want := range map[string]string{
		"codex_cli_rs/0.130.0 (Mac OS 26.1; arm64)": "codex_cli_rs/0.130.0 (Mac OS 26.1; arm64)",
		"  curl/8.0\r\n":         "curl/8.0",
		"a\x00b\tc":              "a b c",
		"bad\xffbyte":            "bad byte",
		"":                       "",
		long:                     strings.Repeat("a", callerAgentMaxBytes-1),
		strings.Repeat("b", 300): strings.Repeat("b", callerAgentMaxBytes),
	} {
		if got := canonicalCallerAgent(raw); got != want {
			t.Errorf("canonicalCallerAgent(%q) = %q; want %q", raw, got, want)
		}
	}
}

func TestCallerDayFollowsTheServersCalendar(t *testing.T) {
	shanghai := time.FixedZone("CST", 8*3600)
	// 23:30 UTC on the 26th is already the 27th in Shanghai.
	at := time.Date(2026, 11, 26, 23, 30, 0, 0, time.UTC)
	if got := callerDate(callerDay(at.In(shanghai))); got != "2026-11-27" {
		t.Fatalf("Shanghai date = %s, want 2026-11-27", got)
	}
	if got := callerDate(callerDay(at)); got != "2026-11-26" {
		t.Fatalf("UTC date = %s, want 2026-11-26", got)
	}
}

func TestOnlyOneRequestInEachIntervalIsSampled(t *testing.T) {
	oldInterval := conf.StatsInterval
	conf.StatsInterval = 1000
	t.Cleanup(func() { conf.StatsInterval = oldInterval })

	p := &ProxyHandler{callerIPs: make(chan callerIPSighting, 4)}
	request := httptest.NewRequest("POST", "/v1/responses", nil)
	request.RemoteAddr = "203.0.113.7:50000"
	request.Header.Set("User-Agent", "codex_cli_rs/0.130.0")
	for _, requests := range []int64{0, 2, 999, 1000, 1002, 2000} {
		p.noteSampledCaller(&models.User{ID: 42, Requests: requests}, request)
	}
	if len(p.callerIPs) != 0 {
		t.Fatalf("%d requests were sampled outside the interval's first", len(p.callerIPs))
	}
	for _, requests := range []int64{1, 1001, 5001} {
		p.noteSampledCaller(&models.User{ID: 42, Requests: requests}, request)
	}
	if len(p.callerIPs) != 3 {
		t.Fatalf("sampled %d of the three interval-crossing requests", len(p.callerIPs))
	}
	if sighting := <-p.callerIPs; sighting.userID != 42 || sighting.ip != "203.0.113.7" || sighting.agent != "codex_cli_rs/0.130.0" {
		t.Fatalf("sighting = %+v", sighting)
	}
}

func TestNotingACallerNeverWaits(t *testing.T) {
	request := httptest.NewRequest("GET", "/dashboard/status", nil)
	request.RemoteAddr = "203.0.113.7:50000"

	// A handler built without the queue, as many tests build it, ignores sightings.
	(&ProxyHandler{}).noteCaller(42, request)

	p := &ProxyHandler{callerIPs: make(chan callerIPSighting, 1)}
	p.noteCaller(42, request)
	p.noteCaller(43, request) // the queue is full: dropped, not blocked
	if len(p.callerIPs) != 1 {
		t.Fatalf("queue holds %d sightings, want 1", len(p.callerIPs))
	}
}

func TestCallerIPWorkerRecordsLearnsAndAnnounces(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	withRateLimitConfig(t, true, redisClient)
	oldQueue, oldMailRedis := emailQueue, conf.MailRedis
	emailQueue, conf.MailRedis = queue.NewEmailClient(mini.Addr(), "", 0), redisClient
	t.Cleanup(func() { emailQueue, conf.MailRedis = oldQueue, oldMailRedis })

	p := &ProxyHandler{}
	user := &models.User{ID: 42, OID: 1, PID: 1, Name: "dev-a", Email: "dev-a@example.com", Status: true}
	p.userCache.Store(uint(42), user)
	guarded := &models.User{ID: 43, OID: 1, PID: 1, Name: "dev-b", Email: "dev-b@example.com", Status: true,
		AllowIPs: models.AllowSet{"198.51.100.0/24": {}}}
	p.userCache.Store(uint(43), guarded)

	// A notice lives for a week from when it is written, so the days are counted
	// back from now.
	later := time.Now()
	start := later.AddDate(0, 0, -10)
	mailsBefore := len(mini.Keys())

	// The first days are learned in silence, an IPv6 host by its /64.
	p.recordCallerIP(callerIPSighting{userID: 42, ip: "198.51.100.1"}, start)
	p.recordCallerIP(callerIPSighting{userID: 42, ip: "2001:db8:1:2:aaaa::1"}, start.AddDate(0, 0, 1))
	p.recordCallerIP(callerIPSighting{userID: 42, ip: "not an address"}, start)
	if news, _ := p.getNews("news:user:42"); len(news) != 0 {
		t.Fatalf("learning produced %d notices", len(news))
	}

	// Later a new address is announced: a notice in the console and a mail.
	p.recordCallerIP(callerIPSighting{userID: 42, ip: "2001:db8:1:2:bbbb::2"}, later) // same /64: known
	if news, _ := p.getNews("news:user:42"); len(news) != 0 {
		t.Fatalf("an address in a known /64 produced %d notices", len(news))
	}
	p.recordCallerIP(callerIPSighting{userID: 42, ip: "203.0.113.7", agent: " OpenAI/Python 2.8.1\n"}, later)
	news, err := p.getNews("news:user:42")
	if err != nil || len(news) != 1 || !strings.Contains(news[0].Content, "203.0.113.7 (OpenAI/Python 2.8.1)") {
		t.Fatalf("notice = %+v, err = %v; want one naming 203.0.113.7 and its agent", news, err)
	}
	if len(mini.Keys()) <= mailsBefore+2 {
		t.Fatalf("no mail was queued: keys = %v", mini.Keys())
	}

	response, err := p.callerIPsFor(user, later)
	if err != nil {
		t.Fatalf("callerIPsFor() error = %v", err)
	}
	if response.Notify != "on" || len(response.IPs) != 3 {
		t.Fatalf("response = %+v, want notify on and three addresses", response)
	}
	today, firstDay := later.Format(conf.DateFormat), start.Format(conf.DateFormat)
	if first := response.IPs[0]; first.IP != "203.0.113.7" || first.UserAgent != "OpenAI/Python 2.8.1" || first.FirstSeen != today || first.LastSeen != today {
		t.Fatalf("most recent address = %+v, want first and last seen %s", first, today)
	}
	if second := response.IPs[1]; second.IP != "2001:db8:1:2::/64" || second.LastSeen != today {
		t.Fatalf("the /64 seen again today = %+v", second)
	}
	if last := response.IPs[2]; last.IP != "198.51.100.1" || last.FirstSeen != firstDay || last.LastSeen != firstDay {
		t.Fatalf("oldest address = %+v, want first and last seen %s", last, firstDay)
	}

	// An account with an allow-list has its addresses recorded and no notice.
	p.recordCallerIP(callerIPSighting{userID: 43, ip: "198.51.100.5"}, start)
	p.recordCallerIP(callerIPSighting{userID: 43, ip: "198.51.100.6"}, later)
	if news, _ := p.getNews("news:user:43"); len(news) != 0 {
		t.Fatalf("an allow-listed account got %d notices", len(news))
	}
	if response, _ := p.callerIPsFor(guarded, later); response.Notify != "allow_list" || len(response.IPs) != 2 {
		t.Fatalf("allow-listed response = %+v", response)
	}
}

// What every proxied request pays, after its response: one remainder.
func BenchmarkNoteSampledCallerOutsideTheSample(b *testing.B) {
	p := &ProxyHandler{callerIPs: make(chan callerIPSighting, callerIPQueueSize)}
	request := httptest.NewRequest("POST", "/v1/responses", nil)
	request.RemoteAddr = "203.0.113.7:50000"
	user := &models.User{ID: 42, Requests: 12345}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		p.noteSampledCaller(user, request)
	}
}

// What one of the three occasions pays: resolving the address and handing it over.
func BenchmarkNoteCaller(b *testing.B) {
	p := &ProxyHandler{callerIPs: make(chan callerIPSighting, callerIPQueueSize)}
	request := httptest.NewRequest("POST", "/v1/responses", nil)
	request.RemoteAddr = "127.0.0.1:50000"
	request.Header.Set("X-Forwarded-For", "203.0.113.7")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		p.noteCaller(42, request)
		select {
		case <-p.callerIPs:
		default:
		}
	}
}
