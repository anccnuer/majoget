package engine

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"legado-tui/internal/jsenv"
	"legado-tui/internal/netx"
	"legado-tui/internal/rule"
	"legado-tui/internal/source"
)

// Session is a per-book-source runtime: one cookie jar, one HTTP client,
// source/book/chapter variables and a frozen source definition.
type Session struct {
	Source *source.BookSource
	Client *netx.Client
	Rules  *rule.Engine

	mu         sync.Mutex
	variable   string
	sourceKV   map[string]string
	bookVars   map[string]map[string]string
	chapterVar map[string]map[string]string

	rateLimit    int
	rateInterval time.Duration
	rateMu       sync.Mutex
	rateTime     time.Time
	rateFreq     int
}

func NewSession(src *source.BookSource, client *netx.Client, rules *rule.Engine) *Session {
	if rules == nil {
		rules = rule.New()
	}
	session := &Session{
		Source: src, Client: client, Rules: rules,
		sourceKV: map[string]string{}, bookVars: map[string]map[string]string{},
		chapterVar: map[string]map[string]string{},
	}
	session.initRateLimit()
	return session
}

func (s *Session) initRateLimit() {
	if s == nil || s.Source == nil {
		return
	}
	raw := strings.TrimSpace(s.Source.ConcurrentRate)
	if raw == "" || raw == "0" {
		return
	}
	if idx := strings.Index(raw, "/"); idx > 0 {
		limit, err1 := strconv.Atoi(strings.TrimSpace(raw[:idx]))
		intervalMs, err2 := strconv.Atoi(strings.TrimSpace(raw[idx+1:]))
		if err1 == nil && err2 == nil && limit > 0 && intervalMs > 0 {
			s.rateLimit = limit
			s.rateInterval = time.Duration(intervalMs) * time.Millisecond
		}
		return
	}
	if intervalMs, err := strconv.Atoi(raw); err == nil && intervalMs > 0 {
		s.rateLimit = 1
		s.rateInterval = time.Duration(intervalMs) * time.Millisecond
	}
}

func (s *Session) waitRateLimit(ctx context.Context) error {
	if s.rateLimit <= 0 || s.rateInterval <= 0 {
		return nil
	}
	for {
		s.rateMu.Lock()
		now := time.Now()
		next := s.rateTime.Add(s.rateInterval)
		if s.rateTime.IsZero() || !now.Before(next) {
			s.rateTime = now
			s.rateFreq = 1
			s.rateMu.Unlock()
			return nil
		}
		if s.rateFreq < s.rateLimit {
			s.rateFreq++
			s.rateMu.Unlock()
			return nil
		}
		wait := next.Sub(now)
		s.rateMu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (s *Session) SetVariable(value string) {
	s.mu.Lock()
	s.variable = value
	s.mu.Unlock()
}

func (s *Session) Variable() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.variable
}

// SetSourceKV restores keyed source variables (source.put/get) from storage.
func (s *Session) SetSourceKV(values map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sourceKV = make(map[string]string, len(values))
	for key, value := range values {
		s.sourceKV[key] = value
	}
}

// SourceKV returns a snapshot of keyed source variables for persistence.
func (s *Session) SourceKV() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.sourceKV))
	for key, value := range s.sourceKV {
		out[key] = value
	}
	return out
}

func decodeVars(raw string) map[string]string {
	out := map[string]string{}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return out
	}
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		// Legado accepts a plain source variable string; keep it under a single
		// legacy key only when it is not JSON object data.
		if strings.HasPrefix(trimmed, "{") {
			return map[string]string{}
		}
		out["_value"] = raw
	}
	return out
}

func encodeVars(vars map[string]string) string {
	if len(vars) == 0 {
		return ""
	}
	encoded, err := json.Marshal(vars)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func (s *Session) bookVarsFor(book Book) map[string]string {
	key := book.BookURL
	if key == "" {
		key = book.SourceURL
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if exists, ok := s.bookVars[key]; ok {
		return exists
	}
	vars := decodeVars(book.Variable)
	s.bookVars[key] = vars
	return vars
}

func (s *Session) rememberBookVars(book Book, vars map[string]string) {
	key := book.BookURL
	if key == "" {
		key = book.SourceURL
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bookVars[key] = vars
}

func (s *Session) chapterVarsFor(bookURL, chapterURL string, chapter Chapter) map[string]string {
	key := chapterURL + "\x00" + bookURL
	s.mu.Lock()
	defer s.mu.Unlock()
	if exists, ok := s.chapterVar[key]; ok {
		return exists
	}
	vars := decodeVars(chapter.Variable)
	s.chapterVar[key] = vars
	return vars
}

func (s *Session) rememberChapterVars(bookURL, chapterURL string, chapter Chapter, vars map[string]string) {
	key := chapterURL + "\x00" + bookURL
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chapterVar[key] = vars
}

func (s *Session) sourceMap() map[string]any {
	src := s.Source
	return map[string]any{
		"bookSourceUrl":     src.BookSourceURL,
		"bookSourceName":    src.BookSourceName,
		"bookSourceGroup":   src.BookSourceGroup,
		"bookSourceType":    src.BookSourceType,
		"customOrder":       src.CustomOrder,
		"bookSourceComment": src.Comment,
		"concurrentRate":    src.ConcurrentRate,
		"enabledCookieJar":  src.CookieJarEnabled(),
		"loginUrl":          src.LoginURL,
		"header":            src.Header,
	}
}

func (s *Session) bookObjectMap(book Book, vars map[string]string) map[string]any {
	if vars == nil {
		vars = decodeVars(book.Variable)
	}
	getVar := func(key string) string { return vars[key] }
	putVar := func(key, value string) bool {
		vars[key] = value
		return true
	}
	getMap := func() map[string]string {
		out := make(map[string]string, len(vars))
		for k, v := range vars {
			out[k] = v
		}
		return out
	}
	return map[string]any{
		"name":               book.Name,
		"author":             book.Author,
		"intro":              book.Intro,
		"kind":               book.Kind,
		"bookUrl":            book.BookURL,
		"tocUrl":             book.TOCURL,
		"coverUrl":           book.CoverURL,
		"latestChapterTitle": book.LastChapter,
		"wordCount":          book.WordCount,
		"origin":             book.SourceURL,
		"originName":         book.SourceName,
		"variable":           encodeVars(vars),
		"getVariable":        getVar,
		"putVariable":        putVar,
		"setVariable":        putVar,
		"getVariableMap":     getMap,
		"put":                putVar,
		"get":                getVar,
	}
}

func (s *Session) chapterObjectMap(book Book, chapter Chapter, vars map[string]string) map[string]any {
	if vars == nil {
		vars = decodeVars(chapter.Variable)
	}
	getVar := func(key string) string { return vars[key] }
	putVar := func(key, value string) bool {
		vars[key] = value
		return true
	}
	getMap := func() map[string]string {
		out := make(map[string]string, len(vars))
		for k, v := range vars {
			out[k] = v
		}
		return out
	}
	return map[string]any{
		"index":          chapter.Index,
		"title":          chapter.Title,
		"url":            chapter.URL,
		"baseUrl":        book.TOCURL,
		"bookUrl":        book.BookURL,
		"isVolume":       chapter.IsVolume,
		"isVip":          chapter.IsVIP,
		"isPay":          chapter.IsVIP,
		"variable":       encodeVars(vars),
		"getVariable":    getVar,
		"putVariable":    putVar,
		"setVariable":    putVar,
		"getVariableMap": getMap,
		"put":            putVar,
		"get":            getVar,
	}
}

func (s *Session) updateBookObject(bookObj map[string]any, book Book) {
	if bookObj == nil {
		return
	}
	bookObj["name"] = book.Name
	bookObj["author"] = book.Author
	bookObj["intro"] = book.Intro
	bookObj["kind"] = book.Kind
	bookObj["bookUrl"] = book.BookURL
	bookObj["tocUrl"] = book.TOCURL
	bookObj["coverUrl"] = book.CoverURL
	bookObj["latestChapterTitle"] = book.LastChapter
	bookObj["wordCount"] = book.WordCount
	bookObj["origin"] = book.SourceURL
	bookObj["originName"] = book.SourceName
}

func (s *Session) newRuleContext(requestCtx context.Context, baseURL, key string, page int) *rule.Context {
	vars := &rule.Vars{
		SourceKV:  s.sourceKV,
		SourceGet: s.Variable,
		SourceSet: s.SetVariable,
	}
	rc := &rule.Context{
		BaseURL:  baseURL,
		Redirect: baseURL,
		Key:      key,
		Page:     page,
		JSLib:    s.Source.JSLib,
		Source:   s.sourceMap(),
		GetVar:   s.Variable,
		SetVar:   s.SetVariable,
		Vars:     vars,
	}
	rc.HTTP = func(req jsenv.HTTPRequest) (jsenv.HTTPResponse, error) {
		return s.scriptHTTP(requestCtx, rc, req)
	}
	return rc
}

func (s *Session) scriptHTTP(requestCtx context.Context, parent *rule.Context, req jsenv.HTTPRequest) (jsenv.HTTPResponse, error) {
	baseURL := s.Source.BookSourceURL
	if parent != nil && parent.BaseURL != "" {
		baseURL = parent.BaseURL
	}
	rc := s.newRuleContext(requestCtx, baseURL, "", 0)
	if parent != nil {
		rc.Book = parent.Book
		rc.Chapter = parent.Chapter
		rc.Key = parent.Key
		rc.Page = parent.Page
		rc.Src = parent.Src
		rc.NextChapterURL = parent.NextChapterURL
		rc.FromBookInfo = parent.FromBookInfo
		rc.Redirect = parent.Redirect
		if parent.Vars != nil {
			rc.Vars = parent.Vars
		}
	}
	spec, err := s.Rules.BuildURL(req.URL, rc)
	if err != nil {
		return jsenv.HTTPResponse{}, err
	}
	if req.Method != "" {
		spec.Method = strings.ToUpper(req.Method)
	}
	if req.Body != "" {
		spec.Body = req.Body
	}
	for key, value := range req.Headers {
		spec.Headers[key] = value
	}
	if req.Timeout > 0 {
		spec.Timeout = req.Timeout
	}
	if req.FollowRedirects != nil {
		spec.FollowRedirects = req.FollowRedirects
	}
	response, err := s.executeSpec(requestCtx, rc, spec)
	if err != nil {
		return jsenv.HTTPResponse{}, err
	}
	headers := map[string]string{}
	for key, values := range response.Header {
		if len(values) > 0 {
			headers[key] = strings.Join(values, ", ")
		}
	}
	return jsenv.HTTPResponse{URL: response.URL, Code: response.Status, Body: response.Body, Header: headers}, nil
}

func (s *Session) executeSpec(requestCtx context.Context, rc *rule.Context, spec rule.URLSpec) (*netx.Response, error) {
	if err := s.waitRateLimit(requestCtx); err != nil {
		return nil, err
	}
	response, err := s.Client.Fetch(requestCtx, netx.Request{
		URL: spec.URL, Method: spec.Method, Body: spec.Body, Headers: spec.Headers,
		Charset: spec.Charset, Retry: spec.Retry, RetryExplicit: spec.RetryExplicit,
		Timeout: spec.Timeout, FollowRedirects: spec.FollowRedirects,
	})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(spec.Type) != "" {
		response.Body = hex.EncodeToString(response.Bytes)
		response.Bytes = []byte(response.Body)
	}
	if strings.TrimSpace(spec.BodyJS) != "" {
		ctxCopy := *rc
		ctxCopy.Src = response.Body
		transformed, scriptErr := s.Rules.String("@js:"+spec.BodyJS, response.Body, &ctxCopy)
		if scriptErr != nil {
			return nil, scriptErr
		}
		response.Body = transformed
	}
	return response, nil
}

// fetch builds and executes the request described by a Legado URL rule.
func (s *Session) fetch(requestCtx context.Context, rawURL, baseURL, key string, page int) (*netx.Response, *rule.Context, error) {
	return s.fetchPrepared(requestCtx, rawURL, baseURL, key, page, nil)
}

func (s *Session) fetchPrepared(requestCtx context.Context, rawURL, baseURL, key string, page int, prepare func(*rule.Context)) (*netx.Response, *rule.Context, error) {
	if strings.TrimSpace(s.Source.MainJS) != "" {
		return nil, nil, &rule.UnsupportedError{Feature: "单文件 JavaScript 书源（mainJs）"}
	}
	rc := s.newRuleContext(requestCtx, baseURL, key, page)
	if prepare != nil {
		prepare(rc)
	}
	spec, err := s.Rules.BuildURL(rawURL, rc)
	if err != nil {
		return nil, rc, err
	}
	response, err := s.executeSpec(requestCtx, rc, spec)
	if err != nil {
		return nil, rc, err
	}
	rc.BaseURL = spec.URL
	rc.Redirect = response.URL
	return response, rc, nil
}

func (s *Session) FetchAsset(requestCtx context.Context, rawURL, referer string) (*netx.Response, error) {
	if s.Source != nil && strings.TrimSpace(s.Source.CoverDecodeJS) != "" {
		return nil, &rule.UnsupportedError{Feature: "封面解码 CoverDecodeJS"}
	}
	headers := map[string]string{}
	if strings.TrimSpace(referer) != "" {
		headers["Referer"] = referer
		headers["Accept"] = "image/avif,image/webp,image/apng,image/*,*/*;q=0.8"
	}
	return s.Client.FetchBinary(requestCtx, netx.Request{
		URL: rawURL, Method: "GET", Headers: headers, Retry: 1, RetryExplicit: true,
	})
}

func resolveReference(base, reference string) string {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(reference), "javascript:") {
		return ""
	}
	urlPart, optionSuffix := splitURLSuffixOptions(reference)
	ref, err := url.Parse(urlPart)
	if err != nil {
		return reference
	}
	var resolved string
	if ref.IsAbs() {
		resolved = ref.String()
	} else if base == "" {
		resolved = urlPart
	} else {
		baseURL, err := url.Parse(base)
		if err != nil {
			resolved = urlPart
		} else {
			resolved = baseURL.ResolveReference(ref).String()
		}
	}
	if optionSuffix != "" {
		resolved += optionSuffix
	}
	return resolved
}

// splitURLSuffixOptions keeps trailing Legado URL options such as
// `,{"charset":"gbk"}` out of net/url normalization.
func splitURLSuffixOptions(raw string) (string, string) {
	lower := strings.ToLower(raw)
	if idx := strings.Index(lower, ",{"); idx > 0 {
		return strings.TrimSpace(raw[:idx]), raw[idx:]
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != ',' {
			continue
		}
		j := i + 1
		for j < len(raw) && (raw[j] == ' ' || raw[j] == '\t' || raw[j] == '\n' || raw[j] == '\r') {
			j++
		}
		if j < len(raw) && raw[j] == '{' {
			return strings.TrimSpace(raw[:i]), raw[i:]
		}
	}
	return raw, ""
}

func sameURL(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == b {
		return true
	}
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	ua.Fragment, ub.Fragment = "", ""
	return ua.String() == ub.String()
}

func boolRule(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "0", "0.0", "false", "no", "not", "null":
		return false
	default:
		return true
	}
}

func formatName(value string) string {
	value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	return strings.Trim(value, "\u3000")
}

func formatAuthor(value string) string {
	value = formatName(value)
	lower := strings.ToLower(value)
	for _, prefix := range []string{"作者：", "作者:", "author:", "author："} {
		if strings.HasPrefix(lower, prefix) {
			value = strings.TrimSpace(value[len(prefix):])
			break
		}
	}
	value = strings.TrimSuffix(value, "著")
	return strings.TrimSpace(value)
}

// classifyError adds stage context while keeping the underlying typed error
// available to callers through errors.As.
func wrapFetchError(stage, sourceURL, pageURL, rawURL string, err error) error {
	if err == nil {
		return nil
	}
	if pageURL == "" {
		pageURL = rawURL
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return stageErr(stage, sourceURL, pageURL, err)
}
