package repo

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func callerIPTestClient(t *testing.T) *RedisClient {
	t.Helper()
	return NewRedisClient(miniredis.RunT(t).Addr(), "", 0)
}

func noteCaller(t *testing.T, r *RedisClient, ip string, day int64, quiet bool) (string, []string) {
	t.Helper()
	status, fresh := noteCallerBy(t, r, ip, "", day, quiet)
	var ips []string
	for _, entry := range fresh {
		ips = append(ips, entry.IP)
	}
	return status, ips
}

func noteCallerBy(t *testing.T, r *RedisClient, ip, agent string, day int64, quiet bool) (string, []CallerIP) {
	t.Helper()
	status, fresh, err := r.NoteCallerIP(7, ip, agent, day, quiet)
	if err != nil {
		t.Fatalf("NoteCallerIP(%s, day %d) error = %v", ip, day, err)
	}
	return status, fresh
}

func callerAgent(t *testing.T, r *RedisClient, ip string, day int64) string {
	t.Helper()
	record, err := r.CallerIPs(7, day)
	if err != nil {
		t.Fatalf("CallerIPs() error = %v", err)
	}
	for _, entry := range record.IPs {
		if entry.IP == ip {
			return entry.UserAgent
		}
	}
	t.Fatalf("%s is not in the record %+v", ip, record.IPs)
	return ""
}

func heldCallerIPs(t *testing.T, r *RedisClient, day int64) []string {
	t.Helper()
	record, err := r.CallerIPs(7, day)
	if err != nil {
		t.Fatalf("CallerIPs() error = %v", err)
	}
	ips := make([]string, 0, len(record.IPs))
	for _, entry := range record.IPs {
		ips = append(ips, entry.IP)
	}
	return ips
}

func TestCallerIPsAreLearnedThenAnnouncedOnceADay(t *testing.T) {
	r := callerIPTestClient(t)
	const start = int64(20000)

	// The first days build the record without a notice.
	if status, _ := noteCaller(t, r, "198.51.100.1", start, false); status != CallerIPLearning {
		t.Fatalf("first address = %q, want learning", status)
	}
	if status, _ := noteCaller(t, r, "198.51.100.1", start, false); status != CallerIPKnown {
		t.Fatalf("same address again = %q, want known", status)
	}
	if status, _ := noteCaller(t, r, "198.51.100.2", start+6, false); status != CallerIPLearning {
		t.Fatalf("address on the last learning day = %q, want learning", status)
	}

	// Afterwards a new address is announced, once a day.
	day := start + 7
	status, fresh := noteCaller(t, r, "203.0.113.1", day, false)
	if status != CallerIPNotice || !reflect.DeepEqual(fresh, []string{"203.0.113.1"}) {
		t.Fatalf("first new address = %q %v, want a notice naming it", status, fresh)
	}
	if status, fresh := noteCaller(t, r, "203.0.113.2", day, false); status != CallerIPNoted || len(fresh) != 0 {
		t.Fatalf("second new address the same day = %q %v, want noted", status, fresh)
	}

	// A known address only has its last day moved.
	if status, _ := noteCaller(t, r, "198.51.100.1", day, false); status != CallerIPKnown {
		t.Fatalf("known address = %q", status)
	}
	record, err := r.CallerIPs(7, day)
	if err != nil {
		t.Fatalf("CallerIPs() error = %v", err)
	}
	if record.Learning || record.Muted {
		t.Fatalf("record flags = learning %v, muted %v", record.Learning, record.Muted)
	}
	for _, entry := range record.IPs {
		if entry.IP == "198.51.100.1" && (entry.FirstDay != start || entry.LastDay != day) {
			t.Fatalf("known address days = %d..%d, want %d..%d", entry.FirstDay, entry.LastDay, start, day)
		}
	}

	// The next day's notice also names what yesterday's left out; on the third
	// day in a row the notices stop, and say so.
	status, fresh = noteCaller(t, r, "203.0.113.3", day+1, false)
	if status != CallerIPNotice || !reflect.DeepEqual(fresh, []string{"203.0.113.2", "203.0.113.3"}) {
		t.Fatalf("second day = %q %v, want a notice naming the two untold addresses", status, fresh)
	}
	status, fresh = noteCaller(t, r, "203.0.113.4", day+2, false)
	if status != CallerIPLast || !reflect.DeepEqual(fresh, []string{"203.0.113.4"}) {
		t.Fatalf("third day in a row = %q %v, want the last notice", status, fresh)
	}
	if status, fresh := noteCaller(t, r, "203.0.113.5", day+9, false); status != CallerIPMuted || len(fresh) != 0 {
		t.Fatalf("after the notices stopped = %q %v, want muted", status, fresh)
	}
	if record, _ := r.CallerIPs(7, day+9); !record.Muted {
		t.Fatal("record does not say the notices stopped")
	}
}

func TestCallerIPNoticesOnSeparateDaysDoNotStop(t *testing.T) {
	r := callerIPTestClient(t)
	noteCaller(t, r, "198.51.100.1", 20000, false)
	for i, day := range []int64{20010, 20012, 20014, 20016} {
		ip := fmt.Sprintf("203.0.113.%d", i+1)
		if status, _ := noteCaller(t, r, ip, day, false); status != CallerIPNotice {
			t.Fatalf("notice %d on day %d = %q, want notice", i+1, day, status)
		}
	}
}

func TestCallerIPsOfAnAllowListedAccountAreRecordedQuietly(t *testing.T) {
	r := callerIPTestClient(t)
	noteCaller(t, r, "198.51.100.1", 20000, true)
	if status, fresh := noteCaller(t, r, "203.0.113.1", 20010, true); status != CallerIPNoted || len(fresh) != 0 {
		t.Fatalf("quiet new address = %q %v, want noted", status, fresh)
	}
	// What was recorded quietly is not announced once the allow-list is gone.
	status, fresh := noteCaller(t, r, "203.0.113.2", 20011, false)
	if status != CallerIPNotice || !reflect.DeepEqual(fresh, []string{"203.0.113.2"}) {
		t.Fatalf("after the allow-list = %q %v, want a notice naming only the new address", status, fresh)
	}
}

func TestCallerIPsKeepTheMostRecentAndForgetTheStale(t *testing.T) {
	r := callerIPTestClient(t)
	const start = int64(20000)

	// One more address than the record holds, each last seen a day later.
	for i := 0; i <= CallerIPCap; i++ {
		noteCaller(t, r, fmt.Sprintf("198.51.100.%d", i+1), start+int64(i), true)
	}
	held := heldCallerIPs(t, r, start+CallerIPCap)
	if len(held) != CallerIPCap || held[0] != fmt.Sprintf("198.51.100.%d", CallerIPCap+1) {
		t.Fatalf("held = %v, want the %d most recent with the newest first", held, CallerIPCap)
	}
	for _, ip := range held {
		if ip == "198.51.100.1" {
			t.Fatalf("held = %v, the least recently seen address was kept", held)
		}
	}

	// An address unseen for the retention is forgotten when the next one arrives,
	// and is already left out when the record is read.
	late := start + CallerIPCap + callerIPRetentionDays - 1
	noteCaller(t, r, "198.51.100.9", late, true)
	if held := heldCallerIPs(t, r, late+1); len(held) != 1 || held[0] != "198.51.100.9" {
		t.Fatalf("held after the retention = %v, want only the address still in use", held)
	}
	noteCaller(t, r, "203.0.113.9", late+1, true)
	if held := heldCallerIPs(t, r, late+1); !reflect.DeepEqual(held, []string{"203.0.113.9", "198.51.100.9"}) {
		t.Fatalf("held = %v, want the two addresses seen within the retention", held)
	}
}

func TestAnAddressLeftOutOfTheDaysNoticeIsAnnouncedOnALaterDay(t *testing.T) {
	r := callerIPTestClient(t)
	noteCaller(t, r, "198.51.100.1", 20000, false)

	// The day's notice goes out for the first new address; the second waits.
	if status, _ := noteCaller(t, r, "203.0.113.1", 20010, false); status != CallerIPNotice {
		t.Fatalf("first new address = %q, want notice", status)
	}
	if status, _ := noteCaller(t, r, "203.0.113.2", 20010, false); status != CallerIPNoted {
		t.Fatalf("second new address = %q, want noted", status)
	}
	if status, _ := noteCaller(t, r, "198.51.100.1", 20010, false); status != CallerIPKnown {
		t.Fatalf("known address the same day = %q, want known", status)
	}

	// No further new address is needed: the next day's first sighting, of an
	// address long known, brings the notice that names what was left out.
	status, fresh := noteCaller(t, r, "198.51.100.1", 20013, false)
	if status != CallerIPNotice || !reflect.DeepEqual(fresh, []string{"203.0.113.2"}) {
		t.Fatalf("later sighting = %q %v, want a notice naming the address left out", status, fresh)
	}
	if status, fresh := noteCaller(t, r, "203.0.113.2", 20014, false); status != CallerIPKnown || len(fresh) != 0 {
		t.Fatalf("once announced = %q %v, want known", status, fresh)
	}
}

func TestAnAddressUnseenForTheRetentionIsNewAgain(t *testing.T) {
	r := callerIPTestClient(t)
	noteCaller(t, r, "198.51.100.1", 20000, false)
	noteCaller(t, r, "198.51.100.2", 20001, false)

	// Another address keeps the record alive past the first one's retention.
	back := int64(20000 + callerIPRetentionDays + 5)
	for day := int64(20010); day < back; day += 10 {
		noteCaller(t, r, "198.51.100.2", day, false)
	}
	status, fresh := noteCaller(t, r, "198.51.100.1", back, false)
	if status != CallerIPNotice || !reflect.DeepEqual(fresh, []string{"198.51.100.1"}) {
		t.Fatalf("address back after the retention = %q %v, want a notice", status, fresh)
	}
	record, err := r.CallerIPs(7, back)
	if err != nil || len(record.IPs) != 2 || record.IPs[0].IP != "198.51.100.1" || record.IPs[0].FirstDay != back {
		t.Fatalf("record = %+v, err = %v; want the returning address first seen today", record, err)
	}
}

func TestALateSightingFromAnEarlierDayChangesNothing(t *testing.T) {
	r := callerIPTestClient(t)
	noteCaller(t, r, "198.51.100.1", 20000, false)
	if status, _ := noteCaller(t, r, "203.0.113.1", 20011, false); status != CallerIPNotice {
		t.Fatalf("new address = %q, want notice", status)
	}

	// Another instance delivers yesterday's sightings after today's.
	if status, _ := noteCaller(t, r, "198.51.100.1", 20010, false); status != CallerIPKnown {
		t.Fatalf("late known sighting = %q, want known", status)
	}
	if status, fresh := noteCaller(t, r, "203.0.113.2", 20010, false); status != CallerIPNoted || len(fresh) != 0 {
		t.Fatalf("late new sighting = %q %v, want noted: today's notice is already out", status, fresh)
	}
	record, _ := r.CallerIPs(7, 20011)
	for _, entry := range record.IPs {
		if entry.IP == "198.51.100.1" && entry.LastDay != 20010 {
			t.Fatalf("known address last day = %d, want 20010", entry.LastDay)
		}
		if entry.IP == "203.0.113.1" && entry.LastDay != 20011 {
			t.Fatalf("today's address last day = %d, want 20011", entry.LastDay)
		}
	}
}

func TestCallerIPsKeepTheLatestUserAgent(t *testing.T) {
	r := callerIPTestClient(t)

	// The agent of the most recent sighting is kept, also within a day, and an
	// agent may itself hold colons.
	noteCallerBy(t, r, "198.51.100.1", "codex_cli_rs/0.130.0", 20000, false)
	if agent := callerAgent(t, r, "198.51.100.1", 20000); agent != "codex_cli_rs/0.130.0" {
		t.Fatalf("agent = %q", agent)
	}
	// A new agent the same day leaves the record's life as the day's first
	// sighting set it.
	if err := r.client.Expire(ctx, callerIPKey(7), time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	noteCallerBy(t, r, "198.51.100.1", "Mozilla/5.0 (X11; Linux x86_64) a:b:c", 20000, false)
	if agent := callerAgent(t, r, "198.51.100.1", 20000); agent != "Mozilla/5.0 (X11; Linux x86_64) a:b:c" {
		t.Fatalf("agent after a second sighting the same day = %q", agent)
	}
	if ttl := r.client.TTL(ctx, callerIPKey(7)).Val(); ttl <= time.Hour-time.Minute || ttl > time.Hour {
		t.Fatalf("TTL after a new agent the same day = %v, want the hour it had", ttl)
	}

	// A late sighting from an earlier day leaves the agent alone.
	noteCallerBy(t, r, "198.51.100.1", "curl/8.0", 20001, false)
	noteCallerBy(t, r, "198.51.100.1", "late/1.0", 20000, false)
	if agent := callerAgent(t, r, "198.51.100.1", 20001); agent != "curl/8.0" {
		t.Fatalf("agent after a late sighting = %q, want curl/8.0", agent)
	}

	// A record written before agents were kept reads without one, stays known,
	// and takes the agent of its next sighting.
	if err := r.client.HSet(ctx, callerIPKey(7), "198.51.100.2", "20000:20000:1").Err(); err != nil {
		t.Fatal(err)
	}
	if agent := callerAgent(t, r, "198.51.100.2", 20001); agent != "" {
		t.Fatalf("agent of an old record = %q", agent)
	}
	if status, _ := noteCallerBy(t, r, "198.51.100.2", "OpenAI/Python 2.8.1", 20001, false); status != CallerIPKnown {
		t.Fatalf("old record = %q, want known", status)
	}
	record, _ := r.CallerIPs(7, 20001)
	for _, entry := range record.IPs {
		if entry.IP == "198.51.100.2" && (entry.UserAgent != "OpenAI/Python 2.8.1" || entry.FirstDay != 20000 || entry.LastDay != 20001) {
			t.Fatalf("old record after a sighting = %+v", entry)
		}
	}

	// A notice names each address with its agent, also one left out of an
	// earlier day's notice.
	if status, fresh := noteCallerBy(t, r, "203.0.113.1", "first/1", 20010, false); status != CallerIPNotice ||
		!reflect.DeepEqual(fresh, []CallerIP{{IP: "203.0.113.1", UserAgent: "first/1"}}) {
		t.Fatalf("notice = %q %+v", status, fresh)
	}
	noteCallerBy(t, r, "203.0.113.2", "second/1", 20010, false)
	noteCallerBy(t, r, "203.0.113.2", "second/2", 20010, false)
	status, fresh := noteCallerBy(t, r, "203.0.113.3", "", 20011, false)
	want := []CallerIP{{IP: "203.0.113.2", UserAgent: "second/2"}, {IP: "203.0.113.3"}}
	if status != CallerIPNotice || !reflect.DeepEqual(fresh, want) {
		t.Fatalf("next day's notice = %q %+v, want %+v", status, fresh, want)
	}
	if agent := callerAgent(t, r, "203.0.113.2", 20011); agent != "second/2" {
		t.Fatalf("agent after the notice = %q", agent)
	}
}
