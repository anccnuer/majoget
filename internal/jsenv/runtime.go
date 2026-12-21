package jsenv

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"

	"github.com/dop251/goja"
	"golang.org/x/net/html"

	"legado-tui/internal/dom"
)

// HTTPRequest is the transport operation exposed to source scripts. It always
// runs through the owning book source's client and cookie jar.
type HTTPRequest struct {
	Method          string
	URL             string
	Body            string
	Headers         map[string]string
	Timeout         time.Duration
	FollowRedirects *bool
}

type HTTPResponse struct {
	URL    string
	Code   int
	Body   string
	Header map[string]string
}

// Env contains the values Legado scripts expect in scope.
type Env struct {
	Result  any
	Src     any
	BaseURL string
	Key     string
	Page    int
	Book    map[string]any
	Chapter map[string]any
	Source  map[string]any
	GetVar  func() string
	SetVar  func(string)
	HTTP    func(HTTPRequest) (HTTPResponse, error)
	Log     func(string)
	// Lib is the source's jsLib, executed in the same runtime before the rule
	// script so helper functions declared there are in scope.
	Lib     string
	Timeout time.Duration

	JavaPut           func(key, value string) string
	JavaGet           func(key string) string
	SourceGetVariable func() string
	SourceSetVariable func(string)
	SourceKVGet       func(key string) string
	SourceKVPut       func(key, value string) string
	SourceKVAll       func() map[string]string
	EvalRule          func(ruleText string, content any, isURL bool) (string, error)
	EvalStrings       func(ruleText string, content any, isURL bool) ([]string, error)
	EvalElements      func(ruleText string, content any) ([]any, error)
	Globals           map[string]any
}

// DOMNodes is the bridge between JavaScript DOM wrappers and the rule engine.
type DOMNodes struct {
	Nodes []*dom.Node
}

var (
	templatePattern  = regexp.MustCompile(`\{\{([\s\S]*?)\}\}`)
	htmlCleanPattern = regexp.MustCompile(`(?is)<(script|style)[^>]*>[\s\S]*?</(script|style)>`)
)

// EvalTemplate expands every {{ expression }} by evaluating it as JavaScript.
func EvalTemplate(template string, env Env) (string, error) {
	var firstErr error
	out := templatePattern.ReplaceAllStringFunc(template, func(match string) string {
		if firstErr != nil {
			return ""
		}
		expr := strings.TrimSpace(match[2 : len(match)-2])
		value, err := Eval(expr, env)
		if err != nil {
			firstErr = err
			return ""
		}
		if value == nil {
			return ""
		}
		return fmt.Sprint(value)
	})
	if firstErr != nil {
		return "", firstErr
	}
	return out, nil
}

// Eval runs a script in a fresh runtime. No Node, file, process or arbitrary
// network APIs are installed; HTTP is only available through env.HTTP.
func Eval(script string, env Env) (result any, err error) {
	result, _, err = evalInternal(script, env)
	return result, err
}

// EvalWithGlobals also returns the values of selected global bindings after
// the script ran. It is used by formatJs style scripts that replace `chapters`.
func EvalWithGlobals(script string, env Env, names ...string) (result any, globals map[string]any, err error) {
	result, vm, err := evalInternalVM(script, env)
	if err != nil {
		return nil, nil, err
	}
	globals = map[string]any{}
	bridge := &bridge{vm: vm, env: env}
	for _, name := range names {
		value := vm.Get(name)
		if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
			continue
		}
		globals[name] = bridge.unwrap(value)
	}
	return result, globals, nil
}

func evalInternal(script string, env Env) (any, map[string]any, error) {
	result, vm, err := evalInternalVM(script, env)
	if err != nil {
		return nil, nil, err
	}
	_ = vm
	return result, nil, nil
}

func evalInternalVM(script string, env Env) (result any, vm *goja.Runtime, err error) {
	timeout := env.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	vm = goja.New()
	vm.SetMaxCallStackSize(1000)
	bridge := &bridge{vm: vm, env: env}

	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("脚本运行时异常: %v", recovered)
			result = nil
		}
	}()

	bridge.installGlobals()
	timer := time.AfterFunc(timeout, func() {
		vm.Interrupt("script timed out")
	})
	defer timer.Stop()

	if env.Lib != "" {
		if _, libErr := vm.RunString(env.Lib); libErr != nil {
			return nil, vm, fmt.Errorf("jsLib 执行失败: %w", libErr)
		}
	}
	value, runErr := vm.RunString(script)
	if runErr != nil {
		var stackErr *goja.StackOverflowError
		if errors.As(runErr, &stackErr) {
			return nil, vm, fmt.Errorf("脚本递归或调用层级过深: %w", runErr)
		}
		return nil, vm, fmt.Errorf("脚本执行失败: %w", runErr)
	}
	return bridge.unwrap(value), vm, nil
}

type bridge struct {
	vm  *goja.Runtime
	env Env
}

func (b *bridge) installGlobals() {
	vm := b.vm
	vm.Set("result", b.toValue(b.env.Result))
	src := b.env.Src
	if src == nil {
		src = b.env.Result
	}
	vm.Set("src", b.toValue(src))
	vm.Set("baseUrl", b.env.BaseURL)
	vm.Set("key", b.env.Key)
	vm.Set("page", b.env.Page)
	if b.env.Book != nil {
		vm.Set("book", vm.ToValue(b.env.Book))
	}
	if b.env.Chapter != nil {
		vm.Set("chapter", vm.ToValue(b.env.Chapter))
	}
	for name, value := range b.env.Globals {
		vm.Set(name, b.toValue(value))
	}

	sourceObj := vm.NewObject()
	for k, v := range b.env.Source {
		_ = sourceObj.Set(k, v)
	}
	_ = sourceObj.Set("getVariable", func() string {
		if b.env.SourceGetVariable != nil {
			return b.env.SourceGetVariable()
		}
		if b.env.GetVar != nil {
			return b.env.GetVar()
		}
		return ""
	})
	_ = sourceObj.Set("setVariable", func(value string) {
		if b.env.SourceSetVariable != nil {
			b.env.SourceSetVariable(value)
		} else if b.env.SetVar != nil {
			b.env.SetVar(value)
		}
	})
	_ = sourceObj.Set("putVariable", func(value string) {
		if b.env.SourceSetVariable != nil {
			b.env.SourceSetVariable(value)
		} else if b.env.SetVar != nil {
			b.env.SetVar(value)
		}
	})
	_ = sourceObj.Set("put", func(key string, value string) string {
		if b.env.SourceKVPut != nil {
			return b.env.SourceKVPut(key, value)
		}
		return value
	})
	_ = sourceObj.Set("get", func(key string) string {
		if b.env.SourceKVGet != nil {
			return b.env.SourceKVGet(key)
		}
		return ""
	})
	_ = sourceObj.Set("getVariableMap", func() map[string]string {
		out := map[string]string{}
		if all := b.env.SourceKVAll; all != nil {
			for key, value := range all() {
				out[key] = value
			}
		}
		if b.env.SourceGetVariable != nil {
			if value := b.env.SourceGetVariable(); value != "" {
				out["_value"] = value
			}
		}
		return out
	})
	if urlValue, ok := b.env.Source["bookSourceUrl"].(string); ok {
		_ = sourceObj.Set("getKey", func() string { return urlValue })
	}
	if nameValue, ok := b.env.Source["bookSourceName"].(string); ok {
		_ = sourceObj.Set("getTag", func() string { return nameValue })
	}
	_ = sourceObj.Set("getSource", func() goja.Value { return sourceObj })
	vm.Set("source", sourceObj)

	console := vm.NewObject()
	logFn := func(call goja.FunctionCall) goja.Value {
		if b.env.Log != nil {
			parts := make([]string, 0, len(call.Arguments))
			for _, arg := range call.Arguments {
				parts = append(parts, fmt.Sprint(arg.Export()))
			}
			b.env.Log(strings.Join(parts, " "))
		}
		return goja.Undefined()
	}
	_ = console.Set("log", logFn)
	vm.Set("console", console)
	vm.Set("log", logFn)
	b.installJava()
	b.installOrg()
}

func (b *bridge) installJava() {
	vm := b.vm
	javaObj := vm.NewObject()

	_ = javaObj.Set("ajax", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return goja.Null()
		}
		urlStr := firstURLArgument(call.Argument(0), vm)
		req := HTTPRequest{Method: "GET", URL: urlStr}
		if len(call.Arguments) > 1 {
			arg := call.Argument(1)
			if arg != nil && !goja.IsUndefined(arg) && !goja.IsNull(arg) {
				if timeoutMs := int64(arg.ToInteger()); timeoutMs > 0 {
					req.Timeout = time.Duration(timeoutMs) * time.Millisecond
				}
			}
		}
		resp, err := b.doHTTP(req)
		if err != nil {
			return vm.ToValue(err.Error())
		}
		return vm.ToValue(resp.Body)
	})

	_ = javaObj.Set("ajaxAll", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return vm.NewArray()
		}
		urls := stringListArgument(call.Argument(0))
		results := make([]any, 0, len(urls))
		for _, urlStr := range urls {
			resp, err := b.doHTTP(HTTPRequest{Method: "GET", URL: urlStr})
			if err != nil {
				resp = HTTPResponse{URL: urlStr, Code: 500, Body: err.Error()}
			}
			results = append(results, b.responseObject(resp))
		}
		return vm.ToValue(results)
	})

	_ = javaObj.Set("ajaxTestAll", func(call goja.FunctionCall) goja.Value {
		return vm.NewArray()
	})

	_ = javaObj.Set("connect", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return goja.Null()
		}
		req := HTTPRequest{Method: "GET", URL: firstURLArgument(call.Argument(0), vm)}
		if len(call.Arguments) > 1 {
			if h := parseHeadersArgument(call.Argument(1), vm); h != nil {
				req.Headers = h
			}
		}
		if len(call.Arguments) > 2 {
			if timeoutMs := int64(call.Argument(2).ToInteger()); timeoutMs > 0 {
				req.Timeout = time.Duration(timeoutMs) * time.Millisecond
			}
		}
		resp, err := b.doHTTP(req)
		if err != nil {
			resp = HTTPResponse{URL: req.URL, Code: 500, Body: err.Error()}
		}
		return b.responseObject(resp)
	})

	_ = javaObj.Set("get", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return vm.ToValue("")
		}
		// Legado overloads java.get(key) for rule/source variables and
		// java.get(url, headers[, timeout]) for HTTP GET, distinguished by arity.
		if len(call.Arguments) == 1 {
			if b.env.JavaGet != nil {
				return vm.ToValue(b.env.JavaGet(call.Argument(0).String()))
			}
			return vm.ToValue("")
		}
		req := HTTPRequest{Method: "GET", URL: firstURLArgument(call.Argument(0), vm)}
		noRedirect := false
		req.FollowRedirects = &noRedirect
		if h := parseHeadersArgument(call.Argument(1), vm); h != nil {
			req.Headers = h
		}
		if len(call.Arguments) > 2 {
			if timeoutMs := int64(call.Argument(2).ToInteger()); timeoutMs > 0 {
				req.Timeout = time.Duration(timeoutMs) * time.Millisecond
			}
		}
		resp, err := b.doHTTP(req)
		if err != nil {
			resp = HTTPResponse{URL: req.URL, Code: 500, Body: err.Error()}
		}
		return b.responseObject(resp)
	})

	_ = javaObj.Set("head", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return goja.Null()
		}
		req := HTTPRequest{Method: "HEAD", URL: firstURLArgument(call.Argument(0), vm)}
		noRedirect := false
		req.FollowRedirects = &noRedirect
		if len(call.Arguments) > 1 {
			if h := parseHeadersArgument(call.Argument(1), vm); h != nil {
				req.Headers = h
			}
		}
		resp, err := b.doHTTP(req)
		if err != nil {
			resp = HTTPResponse{URL: req.URL, Code: 500, Body: err.Error()}
		}
		return b.responseObject(resp)
	})

	_ = javaObj.Set("post", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return goja.Null()
		}
		req := HTTPRequest{
			Method: "POST",
			URL:    firstURLArgument(call.Argument(0), vm),
		}
		noRedirect := false
		req.FollowRedirects = &noRedirect
		if len(call.Arguments) > 1 {
			req.Body = call.Argument(1).String()
		}
		if len(call.Arguments) > 2 {
			if h := parseHeadersArgument(call.Argument(2), vm); h != nil {
				req.Headers = h
			}
		}
		if len(call.Arguments) > 3 {
			if timeoutMs := int64(call.Argument(3).ToInteger()); timeoutMs > 0 {
				req.Timeout = time.Duration(timeoutMs) * time.Millisecond
			}
		}
		resp, err := b.doHTTP(req)
		if err != nil {
			resp = HTTPResponse{URL: req.URL, Code: 500, Body: err.Error()}
		}
		return b.responseObject(resp)
	})

	_ = javaObj.Set("log", func(value any) any {
		if b.env.Log != nil {
			b.env.Log(fmt.Sprint(value))
		}
		return value
	})
	_ = javaObj.Set("logType", func(value any) {
		if b.env.Log != nil {
			if encoded, err := json.Marshal(value); err == nil {
				b.env.Log(string(encoded))
				return
			}
			b.env.Log(fmt.Sprint(value))
		}
	})

	_ = javaObj.Set("put", func(key string, value any) string {
		text := fmt.Sprint(value)
		if b.env.JavaPut != nil {
			return b.env.JavaPut(key, text)
		}
		return text
	})
	_ = javaObj.Set("getString", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return vm.ToValue("")
		}
		ruleText := call.Argument(0).String()
		content, isURL := b.javaRuleContentArguments(call.Arguments[1:])
		if b.env.EvalRule == nil {
			panic(vm.NewGoError(errors.New("java.getString is not available in this context")))
		}
		value, err := b.env.EvalRule(ruleText, content, isURL)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(value)
	})
	_ = javaObj.Set("getStringList", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return vm.ToValue([]string{})
		}
		ruleText := call.Argument(0).String()
		content, isURL := b.javaRuleContentArguments(call.Arguments[1:])
		if b.env.EvalStrings == nil {
			panic(vm.NewGoError(errors.New("java.getStringList is not available in this context")))
		}
		values, err := b.env.EvalStrings(ruleText, content, isURL)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(values)
	})
	_ = javaObj.Set("getElements", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return vm.ToValue([]any{})
		}
		ruleText := call.Argument(0).String()
		var content any
		if len(call.Arguments) > 1 {
			content = b.unwrap(call.Argument(1))
		}
		if b.env.EvalElements == nil {
			panic(vm.NewGoError(errors.New("java.getElements is not available in this context")))
		}
		items, err := b.env.EvalElements(ruleText, content)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return b.elementsValue(items)
	})

	_ = javaObj.Set("base64Decode", func(call goja.FunctionCall) goja.Value {
		text := call.Argument(0).String()
		if decoded, ok := decodeBase64(text); ok {
			return vm.ToValue(decoded)
		}
		return vm.ToValue("")
	})
	_ = javaObj.Set("base64Encode", func(call goja.FunctionCall) goja.Value {
		text := call.Argument(0).String()
		return vm.ToValue(base64.StdEncoding.EncodeToString([]byte(text)))
	})
	_ = javaObj.Set("base64DecodeToByteArray", func(call goja.FunctionCall) goja.Value {
		text := call.Argument(0).String()
		if decoded, ok := decodeBase64(text); ok {
			return vm.ToValue([]byte(decoded))
		}
		return vm.ToValue([]byte{})
	})
	_ = javaObj.Set("hexDecodeToString", func(call goja.FunctionCall) goja.Value {
		decoded, err := hex.DecodeString(strings.TrimSpace(call.Argument(0).String()))
		if err != nil {
			return vm.ToValue("")
		}
		return vm.ToValue(string(decoded))
	})
	_ = javaObj.Set("hexEncodeToString", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(hex.EncodeToString([]byte(call.Argument(0).String())))
	})
	_ = javaObj.Set("md5Encode", func(call goja.FunctionCall) goja.Value {
		sum := md5.Sum([]byte(call.Argument(0).String()))
		return vm.ToValue(hex.EncodeToString(sum[:]))
	})
	_ = javaObj.Set("md5Encode16", func(call goja.FunctionCall) goja.Value {
		sum := md5.Sum([]byte(call.Argument(0).String()))
		encoded := hex.EncodeToString(sum[:])
		return vm.ToValue(encoded[8:24])
	})
	_ = javaObj.Set("encodeURI", func(call goja.FunctionCall) goja.Value {
		text := call.Argument(0).String()
		if len(call.Arguments) > 1 {
			encName := strings.ToLower(strings.TrimSpace(call.Argument(1).String()))
			switch encName {
			case "gbk", "gb2312", "gb18030":
				if converted, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(text)); err == nil {
					return vm.ToValue(percentEncodeBytes(converted))
				}
			case "big5":
				if converted, err := traditionalchinese.Big5.NewEncoder().Bytes([]byte(text)); err == nil {
					return vm.ToValue(percentEncodeBytes(converted))
				}
			}
		}
		return vm.ToValue(url.QueryEscape(text))
	})
	_ = javaObj.Set("htmlFormat", func(call goja.FunctionCall) goja.Value {
		text := call.Argument(0).String()
		text = htmlCleanPattern.ReplaceAllString(text, "")
		return vm.ToValue(strings.TrimSpace(text))
	})
	_ = javaObj.Set("timeFormat", func(call goja.FunctionCall) goja.Value {
		millis := call.Argument(0).ToInteger()
		return vm.ToValue(formatTimeMillis(millis, "2006-01-02 15:04:05"))
	})
	_ = javaObj.Set("timeFormatUTC", func(call goja.FunctionCall) goja.Value {
		millis := call.Argument(0).ToInteger()
		layout := javaTimeLayout(call.Argument(1).String())
		if millis > 1e12 {
			millis = millis / 1000
		}
		offsetHours := 0
		if len(call.Arguments) > 2 {
			offsetHours = int(call.Argument(2).ToInteger())
		}
		zone := time.FixedZone("UTC", offsetHours*3600)
		return vm.ToValue(time.Unix(millis, 0).In(zone).Format(layout))
	})
	_ = javaObj.Set("toNumChapter", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(chineseNumberToArabic(call.Argument(0).String()))
	})
	_ = javaObj.Set("toURL", func(call goja.FunctionCall) goja.Value {
		rawURL := call.Argument(0).String()
		if len(call.Arguments) > 1 {
			if base := call.Argument(1).String(); base != "" {
				if baseURL, err := url.Parse(base); err == nil {
					if ref, err := url.Parse(rawURL); err == nil {
						rawURL = baseURL.ResolveReference(ref).String()
					}
				}
			}
		}
		parsed, err := url.Parse(rawURL)
		if err != nil {
			return vm.NewObject()
		}
		obj := vm.NewObject()
		_ = obj.Set("host", parsed.Hostname())
		origin := parsed.Scheme + "://" + parsed.Host
		_ = obj.Set("origin", origin)
		_ = obj.Set("pathname", parsed.Path)
		params := vm.NewObject()
		for key, values := range parsed.Query() {
			if len(values) > 0 {
				_ = params.Set(key, values[0])
			}
		}
		_ = obj.Set("searchParams", params)
		_ = obj.Set("url", rawURL)
		_ = obj.Set("toString", func() string { return rawURL })
		return obj
	})
	_ = javaObj.Set("strToBytes", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue([]byte(call.Argument(0).String()))
	})
	_ = javaObj.Set("bytesToStr", func(call goja.FunctionCall) goja.Value {
		value := call.Argument(0)
		if arr, ok := value.Export().([]byte); ok {
			return vm.ToValue(string(arr))
		}
		if arr, ok := value.Export().([]any); ok {
			bytes := make([]byte, 0, len(arr))
			for _, item := range arr {
				bytes = append(bytes, byte(int64(item.(float64))))
			}
			return vm.ToValue(string(bytes))
		}
		return vm.ToValue("")
	})
	_ = javaObj.Set("randomUUID", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(randomUUID())
	})
	_ = javaObj.Set("getSource", func(call goja.FunctionCall) goja.Value {
		return vm.Get("source")
	})
	_ = javaObj.Set("getTag", func(call goja.FunctionCall) goja.Value {
		if name, ok := b.env.Source["bookSourceName"].(string); ok {
			return vm.ToValue(name)
		}
		return vm.ToValue("")
	})
	_ = javaObj.Set("refreshBookInfo", func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
	_ = javaObj.Set("refreshBookToc", func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
	_ = javaObj.Set("refreshContent", func(call goja.FunctionCall) goja.Value { return goja.Undefined() })

	// Explicitly unsupported browser/cookie APIs: fail with a clear message so
	// callers report an unsupported capability instead of silently returning
	// empty content.
	for _, name := range []string{"webView", "webViewGetSource", "webViewGetOverrideUrl", "startBrowser", "startBrowserAwait"} {
		methodName := name
		_ = javaObj.Set(methodName, func(call goja.FunctionCall) goja.Value {
			panic(vm.NewGoError(fmt.Errorf("webView 能力暂不支持（java.%s）", methodName)))
		})
	}
	for _, name := range []string{"getCookie", "getLoginInfo", "putLoginHeader", "login"} {
		methodName := name
		_ = javaObj.Set(methodName, func(call goja.FunctionCall) goja.Value {
			panic(vm.NewGoError(fmt.Errorf("Cookie 或登录能力暂不支持（java.%s）", methodName)))
		})
	}

	registerCryptoAPI(vm, javaObj, b)
	vm.Set("java", javaObj)
}

func (b *bridge) installOrg() {
	vm := b.vm
	jsoup := vm.NewObject()
	_ = jsoup.Set("parse", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return b.wrapNodes(nil)
		}
		htmlText := call.Argument(0).String()
		base := ""
		if len(call.Arguments) > 1 {
			base = call.Argument(1).String()
		}
		root, err := dom.ParseHTML(htmlText, base)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return b.wrapNodes([]*dom.Node{root})
	})
	orgObj := vm.NewObject()
	_ = orgObj.Set("jsoup", vm.NewObject())
	jsoupObj := vm.NewObject()
	_ = jsoupObj.Set("Jsoup", jsoup)
	_ = orgObj.Set("jsoup", jsoupObj)
	vm.Set("org", orgObj)
}

func (b *bridge) doHTTP(req HTTPRequest) (HTTPResponse, error) {
	if b.env.HTTP == nil {
		return HTTPResponse{}, errors.New("当前脚本环境未提供 HTTP 能力")
	}
	resp, err := b.env.HTTP(req)
	if err != nil {
		return HTTPResponse{}, fmt.Errorf("脚本发起请求失败: %w", err)
	}
	return resp, nil
}

func firstURLArgument(value goja.Value, vm *goja.Runtime) string {
	if value == nil || goja.IsNull(value) || goja.IsUndefined(value) {
		return ""
	}
	exported := value.Export()
	if list, ok := exported.([]any); ok && len(list) > 0 {
		return fmt.Sprint(list[0])
	}
	if list, ok := exported.([]string); ok && len(list) > 0 {
		return list[0]
	}
	return value.String()
}

func stringListArgument(value goja.Value) []string {
	if value == nil || goja.IsNull(value) || goja.IsUndefined(value) {
		return nil
	}
	switch list := value.Export().(type) {
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			out = append(out, fmt.Sprint(item))
		}
		return out
	case []string:
		return list
	case string:
		return []string{list}
	default:
		if obj, ok := value.(*goja.Object); ok {
			length := int(obj.Get("length").ToInteger())
			out := make([]string, 0, length)
			for i := 0; i < length; i++ {
				out = append(out, obj.Get(strconv.Itoa(i)).String())
			}
			return out
		}
	}
	return nil
}

func (b *bridge) javaRuleContentArguments(args []goja.Value) (any, bool) {
	var content any
	isURL := false
	for _, arg := range args {
		if arg == nil || goja.IsNull(arg) || goja.IsUndefined(arg) {
			continue
		}
		if boolValue, ok := arg.Export().(bool); ok {
			isURL = boolValue
			continue
		}
		unwrapped := b.unwrap(arg)
		if text, ok := unwrapped.(string); ok {
			content = text
		} else if unwrapped != nil {
			content = unwrapped
		}
	}
	return content, isURL
}

func (b *bridge) elementsValue(items []any) goja.Value {
	if len(items) == 0 {
		return b.wrapNodes(nil)
	}
	nodes := make([]*dom.Node, 0, len(items))
	allNodes := true
	for _, item := range items {
		switch v := item.(type) {
		case *dom.Node:
			nodes = append(nodes, v)
		case *DOMNodes:
			if v != nil {
				nodes = append(nodes, v.Nodes...)
			}
		default:
			allNodes = false
		}
	}
	if allNodes {
		return b.wrapNodes(nodes)
	}
	return b.vm.ToValue(items)
}

func (b *bridge) applyRequestOptions(req *HTTPRequest, value goja.Value) {
	if value == nil || goja.IsNull(value) || goja.IsUndefined(value) {
		return
	}
	exported := value.Export()
	options, ok := exported.(map[string]any)
	if !ok {
		return
	}
	if method, ok := options["method"].(string); ok && method != "" {
		req.Method = strings.ToUpper(method)
	}
	if body, ok := options["body"]; ok && body != nil {
		switch v := body.(type) {
		case string:
			req.Body = v
		default:
			encoded, _ := json.Marshal(v)
			req.Body = string(encoded)
		}
	}
	if headers, ok := options["headers"].(map[string]any); ok {
		req.Headers = map[string]string{}
		for k, v := range headers {
			req.Headers[k] = fmt.Sprint(v)
		}
	}
}

func parseHeadersArgument(value goja.Value, vm *goja.Runtime) map[string]string {
	if value == nil || goja.IsNull(value) || goja.IsUndefined(value) {
		return nil
	}
	if text, ok := value.Export().(string); ok {
		var parsed map[string]any
		if json.Unmarshal([]byte(text), &parsed) == nil {
			out := make(map[string]string, len(parsed))
			for k, v := range parsed {
				out[k] = fmt.Sprint(v)
			}
			return out
		}
		return nil
	}
	if object, ok := value.(*goja.Object); ok {
		out := map[string]string{}
		for _, key := range object.Keys() {
			out[key] = object.Get(key).String()
		}
		return out
	}
	return nil
}

func (b *bridge) responseObject(resp HTTPResponse) goja.Value {
	obj := b.vm.NewObject()
	_ = obj.Set("body", b.callableValue(func() string { return resp.Body }))
	_ = obj.Set("url", b.callableValue(func() string { return resp.URL }))
	_ = obj.Set("bodyText", resp.Body)
	_ = obj.Set("urlString", resp.URL)
	_ = obj.Set("code", func() int { return resp.Code })
	_ = obj.Set("statusCode", func() int { return resp.Code })
	_ = obj.Set("headers", func() goja.Value {
		out := b.vm.NewObject()
		for k, v := range resp.Header {
			_ = out.Set(k, v)
		}
		return out
	})
	_ = obj.Set("header", func(name string) string {
		for k, v := range resp.Header {
			if strings.EqualFold(k, name) {
				return v
			}
		}
		return ""
	})
	_ = obj.Set("cookies", func() goja.Value {
		return b.vm.NewObject()
	})
	_ = obj.Set("toString", func() string { return resp.Body })
	return obj
}

func (b *bridge) callableValue(fn func() string) goja.Value {
	value := b.vm.ToValue(fn)
	if obj, ok := value.(*goja.Object); ok {
		_ = obj.Set("toString", func() string { return fn() })
		_ = obj.Set("valueOf", func() string { return fn() })
	}
	return value
}

func percentEncodeBytes(raw []byte) string {
	const upperHex = "0123456789ABCDEF"
	var b strings.Builder
	for _, c := range raw {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '*' {
			b.WriteByte(c)
			continue
		}
		if c == ' ' {
			b.WriteByte('+')
			continue
		}
		b.WriteByte('%')
		b.WriteByte(upperHex[c>>4])
		b.WriteByte(upperHex[c&0x0f])
	}
	return b.String()
}

func (b *bridge) toValue(value any) goja.Value {
	switch v := value.(type) {
	case nil:
		return goja.Null()
	case *dom.Node:
		if v == nil {
			return goja.Null()
		}
		return b.wrapNodes([]*dom.Node{v})
	case []*dom.Node:
		return b.wrapNodes(v)
	case *DOMNodes:
		if v == nil {
			return goja.Null()
		}
		return b.wrapNodes(v.Nodes)
	default:
		return b.vm.ToValue(value)
	}
}

func (b *bridge) wrapNodes(nodes []*dom.Node) goja.Value {
	vm := b.vm
	clone := append([]*dom.Node(nil), nodes...)
	obj := vm.NewObject()
	_ = obj.Set("__legado_nodes", &DOMNodes{Nodes: clone})
	_ = obj.Set("select", func(selector string) goja.Value {
		var selected []*dom.Node
		seen := map[*html.Node]bool{}
		for _, node := range clone {
			if node == nil {
				continue
			}
			items, err := node.Select(selector)
			if err != nil {
				continue
			}
			for _, item := range items {
				if !seen[item.N] {
					seen[item.N] = true
					selected = append(selected, item)
				}
			}
		}
		return b.wrapNodes(selected)
	})
	_ = obj.Set("getElementsByClass", func(class string) goja.Value {
		return b.wrapSelectors(clone, "."+strings.TrimSpace(class))
	})
	_ = obj.Set("getElementById", func(id string) goja.Value {
		return b.wrapSelectors(clone, "#"+strings.TrimSpace(id))
	})
	_ = obj.Set("getElementsByTag", func(tag string) goja.Value {
		return b.wrapSelectors(clone, strings.TrimSpace(tag))
	})
	_ = obj.Set("text", func() string {
		parts := make([]string, 0, len(clone))
		for _, node := range clone {
			if node == nil {
				continue
			}
			if text := node.Text(); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, " ")
	})
	_ = obj.Set("ownText", func() string {
		parts := make([]string, 0, len(clone))
		for _, node := range clone {
			if node == nil {
				continue
			}
			if text := node.OwnText(); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, " ")
	})
	_ = obj.Set("textNodes", func() goja.Value {
		out := make([]string, 0)
		for _, node := range clone {
			if node == nil || node.N == nil {
				continue
			}
			for child := node.N.FirstChild; child != nil; child = child.NextSibling {
				if child.Type == html.TextNode {
					if text := strings.TrimSpace(child.Data); text != "" {
						out = append(out, text)
					}
				}
			}
		}
		return vm.ToValue(out)
	})
	_ = obj.Set("attr", func(name string) string {
		for _, node := range clone {
			if node == nil {
				continue
			}
			if value := node.Attr(name); value != "" {
				return value
			}
		}
		return ""
	})
	_ = obj.Set("absUrl", func(name string) string {
		for _, node := range clone {
			if node == nil {
				continue
			}
			if value := node.AbsAttr(name); value != "" {
				return value
			}
		}
		return ""
	})
	_ = obj.Set("hasAttr", func(name string) bool {
		for _, node := range clone {
			if node != nil && node.Attr(name) != "" {
				return true
			}
		}
		return false
	})
	_ = obj.Set("html", func() string {
		parts := make([]string, 0, len(clone))
		for _, node := range clone {
			if node == nil {
				continue
			}
			parts = append(parts, node.InnerHTML())
		}
		return strings.Join(parts, "")
	})
	_ = obj.Set("outerHtml", func() string {
		parts := make([]string, 0, len(clone))
		for _, node := range clone {
			if node == nil {
				continue
			}
			parts = append(parts, node.OuterHTML())
		}
		return strings.Join(parts, "")
	})
	_ = obj.Set("size", func() int { return len(clone) })
	_ = obj.Set("get", func(index int) goja.Value {
		if index < 0 || index >= len(clone) {
			return goja.Null()
		}
		return b.wrapNodes([]*dom.Node{clone[index]})
	})
	_ = obj.Set("first", func() goja.Value {
		if len(clone) == 0 || clone[0] == nil {
			return goja.Null()
		}
		return b.wrapNodes([]*dom.Node{clone[0]})
	})
	_ = obj.Set("last", func() goja.Value {
		if len(clone) == 0 || clone[len(clone)-1] == nil {
			return goja.Null()
		}
		return b.wrapNodes([]*dom.Node{clone[len(clone)-1]})
	})
	_ = obj.Set("eq", func(index int) goja.Value {
		if index < 0 {
			index += len(clone)
		}
		if index < 0 || index >= len(clone) || clone[index] == nil {
			return goja.Null()
		}
		return b.wrapNodes([]*dom.Node{clone[index]})
	})
	_ = obj.Set("children", func() goja.Value {
		var out []*dom.Node
		for _, node := range clone {
			if node != nil {
				out = append(out, node.Children()...)
			}
		}
		return b.wrapNodes(out)
	})
	_ = obj.Set("parent", func() goja.Value {
		if len(clone) == 0 || clone[0] == nil {
			return goja.Null()
		}
		parent := clone[0].Parent()
		if parent == nil {
			return goja.Null()
		}
		return b.wrapNodes([]*dom.Node{parent})
	})
	_ = obj.Set("body", func() goja.Value {
		return b.wrapSelectors(clone, "body")
	})
	_ = obj.Set("head", func() goja.Value {
		return b.wrapSelectors(clone, "head")
	})
	_ = obj.Set("toString", func() string {
		parts := make([]string, 0, len(clone))
		for _, node := range clone {
			if node == nil {
				continue
			}
			parts = append(parts, node.Text())
		}
		return strings.Join(parts, " ")
	})
	return obj
}

func (b *bridge) wrapSelectors(nodes []*dom.Node, selector string) goja.Value {
	var selected []*dom.Node
	seen := map[*html.Node]bool{}
	for _, node := range nodes {
		if node == nil {
			continue
		}
		items, err := node.Select(selector)
		if err != nil {
			continue
		}
		for _, item := range items {
			if !seen[item.N] {
				seen[item.N] = true
				selected = append(selected, item)
			}
		}
	}
	return b.wrapNodes(selected)
}

func (b *bridge) unwrap(value goja.Value) any {
	if value == nil || goja.IsNull(value) || goja.IsUndefined(value) {
		return nil
	}
	if object, ok := value.(*goja.Object); ok {
		hidden := object.Get("__legado_nodes")
		if hidden != nil && !goja.IsUndefined(hidden) && !goja.IsNull(hidden) {
			if nodes, ok := hidden.Export().(*DOMNodes); ok {
				return nodes
			}
		}
		if object.ClassName() == "Array" {
			length := int(object.Get("length").ToInteger())
			out := make([]any, 0, length)
			for i := 0; i < length; i++ {
				out = append(out, b.unwrap(object.Get(strconv.Itoa(i))))
			}
			return out
		}
	}
	return value.Export()
}

func decodeBase64(text string) (string, bool) {
	text = strings.TrimSpace(text)
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding,
	} {
		if decoded, err := enc.DecodeString(text); err == nil {
			return string(decoded), true
		}
	}
	return "", false
}

func formatTimeMillis(millis int64, layout string) string {
	if millis > 1e12 {
		millis = millis / 1000
	}
	t := time.Unix(millis, 0)
	return t.Format(layout)
}

func javaTimeLayout(format string) string {
	replacer := strings.NewReplacer(
		"yyyy", "2006", "MM", "01", "dd", "02", "HH", "15",
		"mm", "04", "ss", "05", "SSS", "000",
	)
	return replacer.Replace(format)
}

func randomUUID() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16])
}

var chineseDigits = map[rune]int{'零': 0, '〇': 0, '一': 1, '壹': 1, '二': 2, '两': 2, '贰': 2, '三': 3, '叁': 3, '四': 4, '肆': 4, '五': 5, '伍': 5, '六': 6, '陆': 6, '七': 7, '柒': 7, '八': 8, '捌': 8, '九': 9, '玖': 9}

var chineseUnits = map[rune]int{'十': 10, '拾': 10, '百': 100, '佰': 100, '千': 1000, '仟': 1000, '万': 10000, '亿': 100000000}

func chineseNumberToArabic(text string) string {
	runes := []rune(text)
	out := make([]rune, 0, len(runes))
	i := 0
	for i < len(runes) {
		if d, ok := chineseDigits[runes[i]]; ok {
			// If followed by a unit, consume a Chinese numeral group.
			total := 0
			section := 0
			number := 0
			start := i
			for i < len(runes) {
				r := runes[i]
				if d, ok := chineseDigits[r]; ok {
					number = d
					i++
					continue
				}
				if unit, ok := chineseUnits[r]; ok {
					if number == 0 {
						number = 1
					}
					if unit >= 10000 {
						section = (section + number) * unit
						total += section
						section = 0
					} else {
						section += number * unit
					}
					number = 0
					i++
					continue
				}
				break
			}
			if i == start+1 {
				out = append(out, rune('0'+d))
				continue
			}
			_ = start
			total += section + number
			out = append(out, []rune(strconv.Itoa(total))...)
			continue
		}
		out = append(out, runes[i])
		i++
	}
	return string(out)
}

// keep sync imported for future concurrent ajaxAll use
var _ sync.Mutex
