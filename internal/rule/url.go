package rule

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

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
	URL     string
	Method  string
	Body    string
	Headers map[string]string
	Charset string
	Retry   int
}

var (
	urlTemplatePattern = regexp.MustCompile(`\{\{([\s\S]*?)\}\}`)
	urlInlineJSPattern = regexp.MustCompile(`(?is)<js>([\s\S]*?)</js>|@js:([\s\S]*)`)
)

var recognizedURLOptions = map[string]bool{
	"method": true, "body": true, "headers": true, "charset": true, "retry": true,
	"webView": true, "webJs": true, "js": true, "bodyJs": true, "type": true,
	"timeout": true, "webViewDelayTime": true, "dnsIp": true, "proxy": true,
	"followRedirects": true, "cookie": true, "cover": true, "image": true,
}

// BuildURL expands templates, applies URL/body scripts, resolves against the
// context base URL, and rejects browser-only request options.
func (e *Engine) BuildURL(raw string, ctx *Context) (URLSpec, error) {
	if ctx == nil {
		ctx = &Context{}
	}
	spec := URLSpec{Method: "GET", Headers: map[string]string{}}
	urlText, options, hasOptions := splitURLOptions(raw)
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
			}
		}
		if value, ok := optionValue(options, "headers"); ok {
			spec.Headers = parseOptionHeaders(value)
		}
		if value, ok := optionValue(options, "body"); ok && value != nil {
			switch body := value.(type) {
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
	}

	expandedURL, err := e.expandURLTemplate(urlText, ctx, spec.Charset)
	if err != nil {
		return spec, err
	}
	expandedURL, err = expandInlineURLJS(expandedURL, ctx)
	if err != nil {
		return spec, err
	}
	expandedURL = strings.TrimSpace(expandedURL)

	bodyIsJSON := spec.Body != "" && (strings.HasPrefix(strings.TrimSpace(spec.Body), "{") ||
		strings.HasPrefix(strings.TrimSpace(spec.Body), "[") ||
		strings.Contains(strings.ToLower(headerValue(spec.Headers, "content-type")), "json") ||
		strings.EqualFold(optionString(options, "type"), "json"))
	if spec.Body != "" {
		mode := "form"
		if bodyIsJSON {
			mode = "json"
		}
		spec.Body, err = e.expandBodyTemplate(spec.Body, ctx, spec.Charset, mode)
		if err != nil {
			return spec, err
		}
		if bodyJS := optionString(options, "bodyJs"); strings.TrimSpace(bodyJS) != "" {
			env := scriptEnv(ctx, spec.Body, spec.Body)
			value, scriptErr := jsenv.Eval(bodyJS, env)
			if scriptErr != nil {
				return spec, classifyScriptError(scriptErr)
			}
			spec.Body = strings.Join(valueStrings(normalizeScriptResult(value)), "")
		}
	}

	expandedURL, err = resolveURL(ctx.BaseURL, expandedURL)
	if err != nil {
		return spec, err
	}
	if jsCode := optionString(options, "js"); strings.TrimSpace(jsCode) != "" {
		env := scriptEnv(ctx, expandedURL, expandedURL)
		value, scriptErr := jsenv.Eval(jsCode, env)
		if scriptErr != nil {
			return spec, classifyScriptError(scriptErr)
		}
		transformed := strings.TrimSpace(strings.Join(valueStrings(normalizeScriptResult(value)), ""))
		if transformed != "" {
			expandedURL, err = resolveURL(ctx.BaseURL, transformed)
			if err != nil {
				return spec, err
			}
		}
	}
	spec.URL = expandedURL
	return spec, nil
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

func (e *Engine) expandURLTemplate(text string, ctx *Context, charset string) (string, error) {
	return e.expandTextTemplate(text, ctx, func(key string) (string, error) {
		return EncodeKey(key, charset, false), nil
	})
}

func (e *Engine) expandBodyTemplate(text string, ctx *Context, charset, mode string) (string, error) {
	return e.expandTextTemplate(text, ctx, func(key string) (string, error) {
		if mode == "json" {
			encoded, err := json.Marshal(key)
			if err != nil {
				return "", err
			}
			return string(encoded[1 : len(encoded)-1]), nil
		}
		return EncodeKey(key, charset, true), nil
	})
}

func (e *Engine) expandTextTemplate(text string, ctx *Context, encodeKey func(string) (string, error)) (string, error) {
	var firstErr error
	out := urlTemplatePattern.ReplaceAllStringFunc(text, func(match string) string {
		if firstErr != nil {
			return ""
		}
		expr := strings.TrimSpace(match[2 : len(match)-2])
		if expr == "key" {
			encoded, err := encodeKey(ctx.Key)
			if err != nil {
				firstErr = err
				return ""
			}
			return encoded
		}
		if expr == "page" {
			return strconv.Itoa(ctx.Page)
		}
		env := scriptEnv(ctx, "", "")
		value, err := jsenv.Eval(expr, env)
		if err != nil {
			firstErr = classifyScriptError(err)
			return ""
		}
		return strings.Join(valueStrings(normalizeScriptResult(value)), "")
	})
	if firstErr != nil {
		return "", firstErr
	}
	return out, nil
}

func expandInlineURLJS(text string, ctx *Context) (string, error) {
	matches := urlInlineJSPattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text, nil
	}
	var built strings.Builder
	cursor := 0
	for _, match := range matches {
		built.WriteString(text[cursor:match[0]])
		var script string
		if match[2] >= 0 {
			script = text[match[2]:match[3]]
		} else if match[4] >= 0 {
			script = text[match[4]:match[5]]
		}
		current := built.String()
		env := scriptEnv(ctx, current, current)
		value, err := jsenv.Eval(script, env)
		if err != nil {
			return "", classifyScriptError(err)
		}
		built.WriteString(strings.Join(valueStrings(normalizeScriptResult(value)), ""))
		cursor = match[1]
	}
	built.WriteString(text[cursor:])
	return built.String(), nil
}

func splitURLOptions(raw string) (string, map[string]any, bool) {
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
		var options map[string]any
		if err := json.Unmarshal([]byte(raw[j:]), &options); err != nil {
			continue
		}
		hasRecognized := false
		for key := range options {
			for known := range recognizedURLOptions {
				if strings.EqualFold(key, known) {
					hasRecognized = true
					break
				}
			}
		}
		if !hasRecognized {
			continue
		}
		return strings.TrimSpace(raw[:i]), options, true
	}
	return raw, nil, false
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

// EncodeKey percent-encodes the search key using the charset declared by the
// source. Legado sources written for GBK/Big5 sites rely on this.
func EncodeKey(key, charset string, form bool) string {
	enc := encoderFor(charset)
	encodedBytes := []byte(key)
	if enc != nil {
		if converted, err := enc.NewEncoder().Bytes([]byte(key)); err == nil {
			encodedBytes = converted
		}
	}
	const upperHex = "0123456789ABCDEF"
	var b strings.Builder
	for _, c := range encodedBytes {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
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
