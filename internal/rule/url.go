package rule

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"

	"legado-tui/internal/jsenv"
)

// URLSpec is the fully built request described by a Legado URL rule.
type URLSpec struct {
	URL             string
	Method          string
	Body            string
	Headers         map[string]string
	Charset         string
	Retry           int
	RetryExplicit   bool
	Timeout         time.Duration
	FollowRedirects *bool
	Type            string
	BodyJS          string
}

var (
	urlTemplatePattern = regexp.MustCompile(`\{\{([\s\S]*?)\}\}`)
	urlInlineJSPattern = regexp.MustCompile(`(?is)<js>([\s\S]*?)</js>|@js:([\s\S]*)`)
	urlPagePattern     = regexp.MustCompile(`<([^<>]*)>`)
	trailingCommaRe    = regexp.MustCompile(`,\s*([}\]])`)
	jsonLineCommentRe  = regexp.MustCompile(`(?m)//.*$`)
	jsonBlockCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
)

var recognizedURLOptions = map[string]bool{
	"method": true, "body": true, "headers": true, "charset": true, "retry": true,
	"webView": true, "webJs": true, "js": true, "bodyJs": true, "type": true,
	"timeout": true, "webViewDelayTime": true, "dnsIp": true, "resolveIp": true,
	"proxy": true, "followRedirects": true, "cookie": true, "cover": true, "image": true,
	"origin": true, "serverID": true,
}

// BuildURL expands templates, applies URL/body scripts, resolves against the
// context base URL, encodes query/form parameters and rejects browser-only
// request options.
func (e *Engine) BuildURL(raw string, ctx *Context) (URLSpec, error) {
	if ctx == nil {
		ctx = &Context{}
	}
	spec := URLSpec{Method: "GET", Headers: map[string]string{}}
	urlPart, optionsRaw, hasOptions := splitURLOptionsRaw(raw)
	var options map[string]any
	if hasOptions {
		parsed, ok := parseURLOptions(optionsRaw)
		if ok {
			options = parsed
		} else {
			// Not a valid option object; keep the original text as the URL.
			urlPart, hasOptions = raw, false
		}
	}
	if hasOptions {
		if value, ok := optionValue(options, "webView"); ok && truthy(value) {
			return spec, &UnsupportedError{Feature: "书源请求要求 webView"}
		}
		if value, ok := optionValue(options, "webJs"); ok && strings.TrimSpace(fmt.Sprint(value)) != "" {
			return spec, &UnsupportedError{Feature: "书源请求包含 webJs（需要浏览器）"}
		}
		if value, ok := optionValue(options, "method"); ok {
			if method := strings.ToUpper(strings.TrimSpace(fmt.Sprint(value))); method != "" {
				spec.Method = method
			}
		}
		if value, ok := optionValue(options, "charset"); ok {
			spec.Charset = strings.ToLower(strings.TrimSpace(fmt.Sprint(value)))
		}
		if value, ok := optionValue(options, "retry"); ok {
			if retry, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(value))); err == nil {
				if retry < 0 {
					retry = 0
				}
				if retry > 10 {
					retry = 10
				}
				spec.Retry = retry
				spec.RetryExplicit = true
			}
		}
		if value, ok := optionValue(options, "timeout"); ok {
			spec.Timeout = parseTimeoutValue(value)
		}
		if value, ok := optionValue(options, "followRedirects"); ok {
			if parsed, exists := parseOptionalBool(value); exists {
				spec.FollowRedirects = &parsed
			}
		}
		if value, ok := optionValue(options, "type"); ok && value != nil {
			spec.Type = strings.TrimSpace(fmt.Sprint(value))
		}
		if value, ok := optionValue(options, "headers"); ok {
			expanded, err := e.expandOptionTemplates(value, ctx)
			if err != nil {
				return spec, err
			}
			spec.Headers = parseOptionHeaders(expanded)
		}
		if value, ok := optionValue(options, "body"); ok && value != nil {
			expanded, err := e.expandOptionTemplates(value, ctx)
			if err != nil {
				return spec, err
			}
			switch body := expanded.(type) {
			case string:
				spec.Body = body
			default:
				encoded, err := json.Marshal(body)
				if err != nil {
					return spec, fmt.Errorf("URL 选项 body 无法序列化: %w", err)
				}
				spec.Body = string(encoded)
			}
		}
		if value, ok := optionValue(options, "bodyJs"); ok && value != nil {
			expanded, err := e.expandOptionTemplates(value, ctx)
			if err != nil {
				return spec, err
			}
			spec.BodyJS = fmt.Sprint(expanded)
		}
	}

	// Legado runs <js>/@js: before {{...}} and pagination placeholders.
	if strings.Contains(strings.ToLower(urlPart), "<js>") || strings.Contains(strings.ToLower(urlPart), "@js:") {
		var err error
		urlPart, err = e.expandInlineURLJS(urlPart, ctx)
		if err != nil {
			return spec, err
		}
	}
	var err error
	urlPart, err = e.expandURLTemplateRaw(urlPart, ctx)
	if err != nil {
		return spec, err
	}
	urlPart = expandPagePattern(urlPart, ctx.Page)
	urlPart = strings.TrimSpace(urlPart)
	if urlPart == "" {
		return spec, fmt.Errorf("书源生成了空 URL")
	}
	expandedURL, err := resolveURL(ctx.BaseURL, urlPart)
	if err != nil {
		return spec, err
	}

	if hasOptions {
		if value, ok := optionValue(options, "js"); ok {
			jsCode := strings.TrimSpace(fmt.Sprint(value))
			if jsCode != "" {
				expanded, expandErr := e.expandURLTemplateRaw(jsCode, ctx)
				if expandErr != nil {
					return spec, expandErr
				}
				env := e.scriptEnv(ctx, expandedURL, expandedURL)
				value, scriptErr := jsenv.Eval(expanded, env)
				if scriptErr != nil {
					return spec, classifyScriptError(scriptErr)
				}
				transformed := strings.TrimSpace(formatURLScriptValue(normalizeScriptResult(value)))
				if transformed != "" {
					expandedURL, err = resolveURL(ctx.BaseURL, transformed)
					if err != nil {
						return spec, err
					}
				}
			}
		}
	}

	// Query encoding is applied to the whole query like Legado analyzeQuery.
	expandedURL, err = encodeURLQuery(expandedURL, spec.Charset)
	if err != nil {
		return spec, err
	}

	if spec.Body != "" {
		trimmedBody := strings.TrimSpace(spec.Body)
		bodyIsJSON := (strings.HasPrefix(trimmedBody, "{") && strings.HasSuffix(trimmedBody, "}")) ||
			(strings.HasPrefix(trimmedBody, "[") && strings.HasSuffix(trimmedBody, "]")) ||
			strings.Contains(strings.ToLower(headerValue(spec.Headers, "content-type")), "json")
		bodyIsXML := strings.HasPrefix(trimmedBody, "<") && strings.HasSuffix(trimmedBody, ">")
		if spec.Method == "POST" || spec.Method == "PUT" || spec.Method == "PATCH" {
			if !bodyIsJSON && !bodyIsXML {
				spec.Body = encodeFormBody(spec.Body, spec.Charset)
			}
			if headerValue(spec.Headers, "content-type") == "" {
				switch {
				case bodyIsJSON:
					spec.Headers["Content-Type"] = "application/json; charset=UTF-8"
				case bodyIsXML:
					spec.Headers["Content-Type"] = "application/xml; charset=UTF-8"
				}
			}
		}
	}
	spec.URL = expandedURL
	return spec, nil
}

func parseTimeoutValue(value any) time.Duration {
	ms := int64(0)
	switch v := value.(type) {
	case float64:
		ms = int64(v)
	case int:
		ms = int64(v)
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			ms = parsed
		}
	}
	if ms <= 0 {
		return 0
	}
	return time.Duration(ms) * time.Millisecond
}

func parseOptionalBool(value any) (bool, bool) {
	switch v := value.(type) {
	case bool:
		return v, true
	case string:
		lower := strings.ToLower(strings.TrimSpace(v))
		switch lower {
		case "true", "1", "yes":
			return true, true
		case "false", "0", "no":
			return false, true
		}
	case float64:
		return v != 0, true
	}
	return false, false
}

func (e *Engine) expandOptionTemplates(value any, ctx *Context) (any, error) {
	switch v := value.(type) {
	case string:
		return e.expandURLTemplateRaw(v, ctx)
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			expanded, err := e.expandOptionTemplates(item, ctx)
			if err != nil {
				return nil, err
			}
			out[key] = expanded
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			expanded, err := e.expandOptionTemplates(item, ctx)
			if err != nil {
				return nil, err
			}
			out[i] = expanded
		}
		return out, nil
	default:
		return value, nil
	}
}

func resolveURL(base, reference string) (string, error) {
	if reference == "" {
		return "", fmt.Errorf("书源生成了空 URL")
	}
	ref, err := url.Parse(reference)
	if err != nil {
		return "", fmt.Errorf("URL %q 无效: %w", reference, err)
	}
	if ref.IsAbs() {
		return ref.String(), nil
	}
	if base == "" {
		return "", fmt.Errorf("无法解析相对地址 %q：缺少基准 URL", reference)
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("基准 URL %q 无效: %w", base, err)
	}
	return baseURL.ResolveReference(ref).String(), nil
}

func (e *Engine) expandURLTemplateRaw(text string, ctx *Context) (string, error) {
	var firstErr error
	out := urlTemplatePattern.ReplaceAllStringFunc(text, func(match string) string {
		if firstErr != nil {
			return ""
		}
		expr := strings.TrimSpace(match[2 : len(match)-2])
		switch expr {
		case "key":
			return ctx.Key
		case "page":
			return strconv.Itoa(ctx.Page)
		}
		env := e.scriptEnv(ctx, nil, nil)
		value, err := jsenv.Eval(expr, env)
		if err != nil {
			firstErr = classifyScriptError(err)
			return ""
		}
		return formatInterpolatedValue(normalizeScriptResult(value))
	})
	if firstErr != nil {
		return "", firstErr
	}
	return out, nil
}

func expandPagePattern(text string, page int) string {
	if page <= 0 {
		page = 1
	}
	return urlPagePattern.ReplaceAllStringFunc(text, func(match string) string {
		body := match[1 : len(match)-1]
		if !strings.Contains(body, ",") {
			return match
		}
		pages := strings.Split(body, ",")
		index := page - 1
		if index < 0 {
			index = 0
		}
		if index >= len(pages) {
			index = len(pages) - 1
		}
		return strings.TrimSpace(pages[index])
	})
}

func (e *Engine) expandInlineURLJS(text string, ctx *Context) (string, error) {
	matches := urlInlineJSPattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text, nil
	}
	result := text
	cursor := 0
	for _, match := range matches {
		if match[0] > cursor {
			segment := strings.TrimSpace(text[cursor:match[0]])
			if segment != "" {
				result = strings.ReplaceAll(segment, "@result", result)
			}
		}
		var script string
		if match[2] >= 0 {
			script = text[match[2]:match[3]]
		} else if match[4] >= 0 {
			script = text[match[4]:match[5]]
		}
		env := e.scriptEnv(ctx, result, result)
		value, err := jsenv.Eval(script, env)
		if err != nil {
			return "", classifyScriptError(err)
		}
		result = formatURLScriptValue(normalizeScriptResult(value))
		cursor = match[1]
	}
	if cursor < len(text) {
		suffix := strings.TrimSpace(text[cursor:])
		if suffix != "" {
			result = strings.ReplaceAll(suffix, "@result", result)
		}
	}
	return result, nil
}

func formatURLScriptValue(value any) string {
	if value == nil {
		return ""
	}
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return formatInterpolatedValue(v)
	default:
		return formatInterpolatedValue(v)
	}
}

func splitURLOptionsRaw(raw string) (string, string, bool) {
	for i := 0; i < len(raw); i++ {
		if raw[i] != ',' {
			continue
		}
		j := i + 1
		for j < len(raw) && (raw[j] == ' ' || raw[j] == '\t' || raw[j] == '\n' || raw[j] == '\r') {
			j++
		}
		if j >= len(raw) || raw[j] != '{' {
			continue
		}
		if _, ok := parseURLOptions(raw[j:]); !ok {
			continue
		}
		return strings.TrimSpace(raw[:i]), raw[j:], true
	}
	return raw, "", false
}

func parseURLOptions(raw string) (map[string]any, bool) {
	var options map[string]any
	if err := json.Unmarshal([]byte(raw), &options); err != nil {
		cleaned := jsonBlockCommentRe.ReplaceAllString(raw, "")
		cleaned = jsonLineCommentRe.ReplaceAllString(cleaned, "")
		cleaned = trailingCommaRe.ReplaceAllString(cleaned, "$1")
		if err2 := json.Unmarshal([]byte(cleaned), &options); err2 != nil {
			return nil, false
		}
	}
	if len(options) == 0 {
		return nil, false
	}
	// Keep compatibility with the previous stricter behavior: require at least
	// one known URL option key so URLs containing a literal comma+brace are not
	// mistaken for options.
	for key := range options {
		for known := range recognizedURLOptions {
			if strings.EqualFold(key, known) {
				return options, true
			}
		}
	}
	return nil, false
}

func optionValue(options map[string]any, key string) (any, bool) {
	if options == nil {
		return nil, false
	}
	for k, v := range options {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

func optionString(options map[string]any, key string) string {
	value, ok := optionValue(options, key)
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		lower := strings.ToLower(strings.TrimSpace(v))
		return lower != "" && lower != "false" && lower != "0" && lower != "null"
	case float64:
		return v != 0
	default:
		return true
	}
}

func parseOptionHeaders(value any) map[string]string {
	out := map[string]string{}
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			out[key] = fmt.Sprint(item)
		}
	case string:
		text := strings.TrimSpace(v)
		if strings.HasPrefix(text, "{") {
			var parsed map[string]any
			if json.Unmarshal([]byte(text), &parsed) == nil {
				for key, item := range parsed {
					out[key] = fmt.Sprint(item)
				}
				return out
			}
		}
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if name, headerValue, ok := strings.Cut(line, ":"); ok {
				out[strings.TrimSpace(name)] = strings.TrimSpace(headerValue)
			}
		}
	}
	return out
}

func headerValue(headers map[string]string, name string) string {
	for key, value := range headers {
		if strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}

func encodeURLQuery(rawURL, charset string) (string, error) {
	pos := strings.IndexByte(rawURL, '?')
	if pos < 0 {
		return rawURL, nil
	}
	base := rawURL[:pos]
	rest := rawURL[pos+1:]
	fragment := ""
	if idx := strings.IndexByte(rest, '#'); idx >= 0 {
		fragment = rest[idx:]
		rest = rest[:idx]
	}
	if strings.TrimSpace(rest) == "" {
		return rawURL, nil
	}
	encoded := encodeQueryParams(rest, charset)
	return base + "?" + encoded + fragment, nil
}

// encodeQueryParams encodes a query string while preserving the RFC3986
// reserved delimiters that separate parameters. Spaces become %20.
func encodeQueryParams(query, charset string) string {
	if strings.EqualFold(strings.TrimSpace(charset), "escape") {
		return query
	}
	if looksEncodedQuery(query) {
		return query
	}
	return percentEncode(query, charset, false, "!$%&()*+,/:;=?@[]")
}

func encodeFormBody(body, charset string) string {
	if strings.EqualFold(strings.TrimSpace(charset), "escape") {
		return body
	}
	if body == "" {
		return body
	}
	parts := strings.Split(body, "&")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			out = append(out, "")
			continue
		}
		key, value, hasEq := strings.Cut(part, "=")
		encodedKey := encodeFormComponent(key, charset)
		if !hasEq {
			out = append(out, encodedKey)
			continue
		}
		out = append(out, encodedKey+"="+encodeFormComponent(value, charset))
	}
	return strings.Join(out, "&")
}

func encodeFormComponent(value, charset string) string {
	if looksEncodedComponent(value) {
		return value
	}
	return percentEncode(value, charset, true, "-_.*")
}

func looksEncodedQuery(query string) bool {
	for _, r := range query {
		if r > 127 || r == ' ' || r == '"' || r == '<' || r == '>' || r == '#' || r == '{' || r == '}' || r == '|' || r == '\\' || r == '^' || r == '`' || r == '\n' || r == '\r' || r == '\t' {
			return false
		}
	}
	return true
}

func looksEncodedComponent(value string) bool {
	if !strings.Contains(value, "%") {
		return false
	}
	for _, r := range value {
		if r > 127 || r == ' ' {
			return false
		}
	}
	return true
}

// percentEncode encodes non-safe bytes using the requested charset. Reserved
// characters listed in safe are emitted unchanged.
func percentEncode(text, charset string, form bool, safe string) string {
	enc := encoderFor(charset)
	raw := []byte(text)
	if enc != nil {
		if converted, err := enc.NewEncoder().Bytes([]byte(text)); err == nil {
			raw = converted
		}
	}
	const upperHex = "0123456789ABCDEF"
	var b strings.Builder
	for _, c := range raw {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '~' {
			b.WriteByte(c)
			continue
		}
		if strings.IndexByte(safe, c) >= 0 {
			b.WriteByte(c)
			continue
		}
		if form && c == ' ' {
			b.WriteByte('+')
			continue
		}
		b.WriteByte('%')
		b.WriteByte(upperHex[c>>4])
		b.WriteByte(upperHex[c&0x0f])
	}
	return b.String()
}

// EncodeKey percent-encodes text using the charset declared by the source.
// Kept for backward compatibility with callers/tests.
func EncodeKey(key, charset string, form bool) string {
	safe := "-_.~"
	if form {
		safe = "-_.*"
	}
	return percentEncode(key, charset, form, safe)
}

func encoderFor(charset string) encoding.Encoding {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "", "utf-8", "utf8":
		return unicode.UTF8
	case "gbk", "gb2312", "gb_2312", "x-gbk":
		return simplifiedchinese.GBK
	case "gb18030":
		return simplifiedchinese.GB18030
	case "big5", "big-5":
		return traditionalchinese.Big5
	case "shift_jis", "shift-jis", "sjis", "windows-31j":
		return japanese.ShiftJIS
	case "euc-jp", "eucjp":
		return japanese.EUCJP
	case "euc-kr", "euckr":
		return korean.EUCKR
	case "windows-1252", "cp1252", "iso-8859-1", "latin1":
		return charmap.Windows1252
	default:
		return unicode.UTF8
	}
}
