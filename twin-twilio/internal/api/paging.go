package api

import (
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPageSize = 50
	maxPageSize     = 1000
)

// pageParams are the paging inputs every Twilio list accepts (pag-001, pag-002).
type pageParams struct {
	Page     int // 0-based
	PageSize int // 1 to 1000, default 50
}

// parsePageParams reads PageSize and Page. PageSize above 1000 is capped to
// 1000 (observed: 5000 became 1000); a missing, non-numeric or non-positive
// PageSize falls back to the default, and a bad Page to 0. PageToken is opaque
// and carries no state the emulator needs: Page and PageSize locate the page.
func parsePageParams(q url.Values) pageParams {
	p := pageParams{PageSize: defaultPageSize}
	if n, err := strconv.Atoi(q.Get("PageSize")); err == nil && n >= 1 {
		p.PageSize = min(n, maxPageSize)
	}
	if n, err := strconv.Atoi(q.Get("Page")); err == nil && n >= 0 {
		p.Page = n
	}
	return p
}

// window returns the slice of items on the page and its start offset.
func window[T any](items []T, p pageParams) ([]T, int) {
	start := len(items)
	if p.Page <= len(items)/p.PageSize {
		start = p.Page * p.PageSize
	}
	end := min(start+p.PageSize, len(items))
	out := make([]T, end-start)
	copy(out, items[start:end])
	return out, start
}

// pageQuery rebuilds a list query for another page: PageSize and Page first,
// then the PageToken when there is one, then every other parameter the caller
// sent (filters) in a stable order.
func pageQuery(q url.Values, page, size int, token string) string {
	parts := []string{"PageSize=" + strconv.Itoa(size), "Page=" + strconv.Itoa(page)}
	if token != "" {
		parts = append(parts, "PageToken="+url.QueryEscape(token))
	}
	var keys []string
	for k := range q {
		if k != "PageSize" && k != "Page" && k != "PageToken" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range q[k] {
			parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

// page2010 wraps a list in the 2010 API envelope (pag-001): the plural key plus
// uri, first_page_uri, next_page_uri, previous_page_uri, page, page_size,
// start and end, with relative URIs. sid names an item's SID, which seeds the
// next page's PageToken ("PA" plus the last SID, as observed on Applications).
func page2010[T any](r *http.Request, key string, items []T, sid func(T) string) map[string]any {
	p := parsePageParams(r.URL.Query())
	q := r.URL.Query()
	rows, start := window(items, p)
	uri := func(page int, token string) string {
		return r.URL.Path + "?" + pageQuery(q, page, p.PageSize, token)
	}

	var next, prev any
	if start+len(rows) < len(items) && len(rows) > 0 {
		next = uri(p.Page+1, "PA"+sid(rows[len(rows)-1]))
	}
	if p.Page > 0 {
		prev = uri(p.Page-1, "")
	}
	end := 0
	if len(rows) > 0 {
		end = start + len(rows) - 1
	}
	return map[string]any{
		key:                 rows,
		"uri":               uri(p.Page, ""),
		"first_page_uri":    uri(0, ""),
		"next_page_uri":     next,
		"previous_page_uri": prev,
		"page":              p.Page,
		"page_size":         p.PageSize,
		"start":             start,
		"end":               end,
	}
}

// pageMeta wraps a list in the v1 and v2 envelope (pag-002): the plural key plus
// meta {first_page_url, previous_page_url, next_page_url, key, page, page_size,
// url} with absolute URLs on the origin the caller reached. The next
// PageToken is "PT" plus the last SID, as observed on Messaging v1.
func pageMeta[T any](r *http.Request, key string, items []T, sid func(T) string) map[string]any {
	p := parsePageParams(r.URL.Query())
	q := r.URL.Query()
	rows, start := window(items, p)
	origin := requestOrigin(r)
	link := func(page int, token string) string {
		return origin + r.URL.Path + "?" + pageQuery(q, page, p.PageSize, token)
	}

	var next, prev any
	if start+len(rows) < len(items) && len(rows) > 0 {
		next = link(p.Page+1, "PT"+sid(rows[len(rows)-1]))
	}
	if p.Page > 0 {
		prev = link(p.Page-1, "")
	}
	return map[string]any{
		key: rows,
		"meta": map[string]any{
			"first_page_url":    link(0, ""),
			"previous_page_url": prev,
			"next_page_url":     next,
			"key":               key,
			"page":              p.Page,
			"page_size":         p.PageSize,
			"url":               link(p.Page, ""),
		},
	}
}

// requestOrigin is scheme://host as the caller addressed the emulator, so the
// absolute links an SDK follows lead back to it.
func requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if v := r.Header.Get("X-Forwarded-Proto"); v != "" {
		scheme = strings.TrimSpace(strings.Split(v, ",")[0])
	}
	host := r.Host
	if v := r.Header.Get("X-Forwarded-Host"); v != "" {
		host = strings.TrimSpace(strings.Split(v, ",")[0])
	}
	return scheme + "://" + host
}

// dateSentFilter is the DateSent, DateSent< and DateSent> comparison on a
// Messages list (pag-003, DOCUMENTED: twilio-oai 2.10.0 api-v2010). A value is
// YYYY-MM-DD or an RFC 3339 / ISO 8601 date-time. DateSent matches the same
// UTC day (or the same second for a date-time); DateSent< keeps messages sent
// on or before the value (through the end of the day for a bare date); DateSent>
// keeps messages sent on or after it. The vendor accepted an invalid value
// silently on an empty list and the semantics are not observable without
// messages, so an unparseable value is ignored rather than refused.
type dateSentFilter struct {
	eq, before, after *dateBound
}

type dateBound struct {
	t       time.Time
	dayOnly bool
}

func parseDateBound(s string) *dateBound {
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return &dateBound{t: t.UTC(), dayOnly: true}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return &dateBound{t: t.UTC()}
		}
	}
	return nil
}

func parseDateSentFilter(q url.Values) dateSentFilter {
	return dateSentFilter{
		eq:     parseDateBound(q.Get("DateSent")),
		before: parseDateBound(q.Get("DateSent<")),
		after:  parseDateBound(q.Get("DateSent>")),
	}
}

// match reports whether a message sent at t passes every filter that was given.
func (f dateSentFilter) match(t time.Time) bool {
	t = t.UTC()
	if b := f.eq; b != nil {
		if b.dayOnly {
			if t.Format("2006-01-02") != b.t.Format("2006-01-02") {
				return false
			}
		} else if !t.Truncate(time.Second).Equal(b.t) {
			return false
		}
	}
	if b := f.before; b != nil {
		limit := b.t
		if b.dayOnly {
			limit = limit.AddDate(0, 0, 1).Add(-time.Nanosecond)
		}
		if t.After(limit) {
			return false
		}
	}
	if b := f.after; b != nil && t.Before(b.t) {
		return false
	}
	return true
}
