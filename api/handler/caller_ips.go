package handler

import (
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"
)

// Where a key is used from is looked at on three occasions only, each of them
// already slow and each a moment an unfamiliar address matters: an account
// coming back into memory, a call on the management or console API, and one
// proxied request in every conf.StatsInterval. A request for an account in
// memory is otherwise served without its address being read at all.
//
// An occasion only hands the account and the address to callerIPWorker; the
// record itself lives in Redis (repo.NoteCallerIP).

type callerIPSighting struct {
	userID uint
	ip     string
	agent  string
}

const (
	callerIPQueueSize = 1024
	// A user agent is kept to this many bytes.
	callerAgentMaxBytes = 256
)

// noteCaller hands a sighting to the worker and never waits for it: a full
// queue drops the sighting, and a later occasion sees the address again.
func (p *ProxyHandler) noteCaller(userID uint, r *http.Request) {
	if p == nil || p.callerIPs == nil || userID == 0 || r == nil {
		return
	}
	select {
	case p.callerIPs <- callerIPSighting{userID: userID, ip: conf.GetClientIP(r), agent: r.UserAgent()}:
	default:
	}
}

// noteSampledCaller is the third occasion: the request that carried the
// account's count across a multiple of conf.StatsInterval, after its response.
func (p *ProxyHandler) noteSampledCaller(user *models.User, r *http.Request) {
	if user != nil && conf.StatsInterval > 0 && (user.Requests-1)%conf.StatsInterval == 0 {
		p.noteCaller(user.ID, r)
	}
}

// canonicalCallerIP is the form an address is recorded in. An IPv6 host changes
// its address within its /64 as a matter of course, so the /64 is the place.
func canonicalCallerIP(raw string) (string, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is4() {
		return addr.String(), true
	}
	prefix, err := addr.Prefix(64)
	if err != nil {
		return "", false
	}
	return prefix.String(), true
}

// canonicalCallerAgent is the form a user agent is recorded in: printable,
// trimmed and cut to callerAgentMaxBytes on a character boundary.
func canonicalCallerAgent(raw string) string {
	agent := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, raw))
	if len(agent) <= callerAgentMaxBytes {
		return agent
	}
	cut := callerAgentMaxBytes
	for !utf8.RuneStart(agent[cut]) {
		cut--
	}
	return strings.TrimSpace(agent[:cut])
}

// callerDay numbers the days of the server's calendar from the Unix epoch.
func callerDay(t time.Time) int64 {
	_, offset := t.Zone()
	return (t.Unix() + int64(offset)) / 86400
}

func callerDate(day int64) string {
	return time.Unix(day*86400, 0).UTC().Format(conf.DateFormat)
}

func (p *ProxyHandler) callerIPWorker() {
	for sighting := range p.callerIPs {
		p.recordCallerIP(sighting, time.Now())
	}
}

func (p *ProxyHandler) recordCallerIP(sighting callerIPSighting, now time.Time) {
	ip, ok := canonicalCallerIP(sighting.ip)
	if !ok || conf.Redis == nil {
		return
	}
	user, found := getUserByID(sighting.userID, p)
	if !found || user == nil || !user.Status {
		return
	}
	// An allow-list already decides where the key is used from.
	quiet := len(user.AllowIPs) > 0
	status, fresh, err := conf.Redis.NoteCallerIP(user.ID, ip, canonicalCallerAgent(sighting.agent), callerDay(now), quiet)
	if err != nil {
		log.Printf("callerIPWorker: failed to record %s for user %d: %v", ip, user.ID, err)
		return
	}
	if status != repo.CallerIPNotice && status != repo.CallerIPLast {
		return
	}
	last := status == repo.CallerIPLast
	p.addCallerIPNews(user, fresh, last, now)
	if err := SendNewCallerIPEmail(p, user, fresh, last); err != nil {
		log.Printf("callerIPWorker: failed to mail user %d about %v: %v", user.ID, fresh, err)
	}
}

func (p *ProxyHandler) addCallerIPNews(user *models.User, fresh []repo.CallerIP, last bool, now time.Time) {
	named := make([]string, 0, len(fresh))
	for _, entry := range fresh {
		if entry.UserAgent == "" {
			named = append(named, entry.IP)
		} else {
			named = append(named, entry.IP+" ("+entry.UserAgent+")")
		}
	}
	content := fmt.Sprintf("Your API key was used from an address it has not been used from before: %s. If this was not you, rotate your key.", strings.Join(named, ", "))
	if last {
		content += " Your addresses have changed several days in a row, so no further notices of this kind will be sent."
	}
	news := &News{
		Title:     "New IP",
		Content:   content,
		CreatedAt: now,
		ExpiresAt: now.Add(7 * 24 * time.Hour),
		CreatedBy: "system",
	}
	if err := p.addNews(fmt.Sprintf("news:user:%d", user.ID), news); err != nil {
		log.Printf("callerIPWorker: failed to add notice for user %d: %v", user.ID, err)
	}
}

// callerIPsResponse is GET /dashboard/ips.
type callerIPsResponse struct {
	Object string          `json:"object"`
	Notify string          `json:"notify"`
	IPs    []callerIPEntry `json:"ips"`
}

type callerIPEntry struct {
	IP        string `json:"ip"`
	UserAgent string `json:"user_agent"`
	FirstSeen string `json:"first_seen"`
	LastSeen  string `json:"last_seen"`
}

func (p *ProxyHandler) callerIPsFor(user *models.User, now time.Time) (*callerIPsResponse, error) {
	response := &callerIPsResponse{Object: "caller_ips", Notify: "on", IPs: []callerIPEntry{}}
	if conf.Redis == nil {
		return response, nil
	}
	record, err := conf.Redis.CallerIPs(user.ID, callerDay(now))
	if err != nil {
		return nil, err
	}
	switch {
	case len(user.AllowIPs) > 0:
		response.Notify = "allow_list"
	case record.Muted:
		response.Notify = "muted"
	case record.Learning:
		response.Notify = "learning"
	}
	for _, entry := range record.IPs {
		response.IPs = append(response.IPs, callerIPEntry{
			IP:        entry.IP,
			UserAgent: entry.UserAgent,
			FirstSeen: callerDate(entry.FirstDay),
			LastSeen:  callerDate(entry.LastDay),
		})
	}
	return response, nil
}
