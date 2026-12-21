package netx

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

type CookieRecord struct {
	Name     string    `json:"name"`
	Value    string    `json:"value"`
	Domain   string    `json:"domain"`
	Path     string    `json:"path"`
	Expires  time.Time `json:"expires,omitempty"`
	Secure   bool      `json:"secure,omitempty"`
	HttpOnly bool      `json:"httpOnly,omitempty"`
	HostOnly bool      `json:"hostOnly,omitempty"`
}

// Jar is a small persistent RFC 6265-style cookie jar. It stores cookies per
// book source so switching sources does not leak authentication state.
type Jar struct {
	mu      sync.Mutex
	entries map[string]CookieRecord
}

func NewJar() *Jar {
	return &Jar{entries: map[string]CookieRecord{}}
}

func (j *Jar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	if u == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	host := strings.ToLower(u.Hostname())
	for _, cookie := range cookies {
		if cookie == nil || cookie.Name == "" {
			continue
		}
		record := CookieRecord{
			Name: cookie.Name, Value: cookie.Value, Path: cookie.Path,
			Secure: cookie.Secure, HttpOnly: cookie.HttpOnly,
		}
		expires := cookie.Expires
		if cookie.MaxAge < 0 {
			expires = now.Add(-time.Second)
		} else if cookie.MaxAge > 0 {
			expires = now.Add(time.Duration(cookie.MaxAge) * time.Second)
		}
		record.Expires = expires
		if record.Path == "" || !strings.HasPrefix(record.Path, "/") {
			record.Path = defaultCookiePath(u.Path)
		}
		domain := strings.ToLower(strings.TrimPrefix(cookie.Domain, "."))
		if domain == "" {
			record.Domain = host
			record.HostOnly = true
		} else {
			if !domainMatch(host, domain) {
				continue
			}
			record.Domain = domain
		}
		key := cookieKey(record)
		if !record.Expires.IsZero() && record.Expires.Before(now) {
			delete(j.entries, key)
			continue
		}
		j.entries[key] = record
	}
}

func (j *Jar) Cookies(u *url.URL) []*http.Cookie {
	if u == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	host := strings.ToLower(u.Hostname())
	secure := u.Scheme == "https"
	path := u.Path
	if path == "" {
		path = "/"
	}
	var matched []CookieRecord
	for key, record := range j.entries {
		if !record.Expires.IsZero() && record.Expires.Before(now) {
			delete(j.entries, key)
			continue
		}
		if record.Secure && !secure {
			continue
		}
		if record.HostOnly {
			if host != record.Domain {
				continue
			}
		} else if !domainMatch(host, record.Domain) {
			continue
		}
		if !pathMatch(path, record.Path) {
			continue
		}
		matched = append(matched, record)
	}
	sort.SliceStable(matched, func(a, b int) bool {
		if len(matched[a].Path) != len(matched[b].Path) {
			return len(matched[a].Path) > len(matched[b].Path)
		}
		return matched[a].Name < matched[b].Name
	})
	out := make([]*http.Cookie, 0, len(matched))
	for _, record := range matched {
		out = append(out, &http.Cookie{
			Name: record.Name, Value: record.Value, Domain: record.Domain,
			Path: record.Path, Expires: record.Expires, Secure: record.Secure, HttpOnly: record.HttpOnly,
		})
	}
	return out
}

// SetRaw adds cookies from a manually entered "name=value; name2=value2"
// header for the given page URL, as copied from a browser.
func (j *Jar) SetRaw(pageURL, cookieHeader string) error {
	parsed, err := url.Parse(strings.TrimSpace(pageURL))
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("无效的 URL: %q", pageURL)
	}
	now := time.Now().AddDate(1, 0, 0)
	var cookies []*http.Cookie
	for _, part := range strings.Split(cookieHeader, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, value, ok := strings.Cut(part, "=")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		cookies = append(cookies, &http.Cookie{
			Name: strings.TrimSpace(name), Value: strings.TrimSpace(value),
			Path: "/", Expires: now,
		})
	}
	if len(cookies) == 0 {
		return fmt.Errorf("Cookie 内容为空或格式不正确")
	}
	j.SetCookies(parsed, cookies)
	return nil
}

func (j *Jar) Records() []CookieRecord {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]CookieRecord, 0, len(j.entries))
	for _, record := range j.entries {
		out = append(out, record)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Domain != out[b].Domain {
			return out[a].Domain < out[b].Domain
		}
		if out[a].Path != out[b].Path {
			return out[a].Path < out[b].Path
		}
		return out[a].Name < out[b].Name
	})
	return out
}

func (j *Jar) Load(records []CookieRecord) {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	for _, record := range records {
		if record.Name == "" || (!record.Expires.IsZero() && record.Expires.Before(now)) {
			continue
		}
		if record.Path == "" {
			record.Path = "/"
		}
		j.entries[cookieKey(record)] = record
	}
}

func cookieKey(record CookieRecord) string {
	return fmt.Sprintf("%s|%s|%s|%t", record.Domain, record.Path, record.Name, record.HostOnly)
}

func defaultCookiePath(requestPath string) string {
	if requestPath == "" || requestPath[0] != '/' {
		return "/"
	}
	idx := strings.LastIndex(requestPath, "/")
	if idx <= 0 {
		return "/"
	}
	return requestPath[:idx]
}

func domainMatch(host, domain string) bool {
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func pathMatch(requestPath, cookiePath string) bool {
	if requestPath == cookiePath {
		return true
	}
	if !strings.HasPrefix(requestPath, cookiePath) {
		return false
	}
	if strings.HasSuffix(cookiePath, "/") {
		return true
	}
	return len(requestPath) > len(cookiePath) && requestPath[len(cookiePath)] == '/'
}
