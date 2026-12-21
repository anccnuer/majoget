package jsenv

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/dop251/goja"
	"golang.org/x/net/html"

	"legado-tui/internal/dom"
)

// HTTPRequest is the transport operation exposed to source scripts. It always
// runs through the owning book source's client and cookie jar.
type HTTPRequest struct {
	Method  string
	URL     string
	Body    string
	Headers map[string]string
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
}

// DOMNodes is the bridge between JavaScript DOM wrappers and the rule engine.
type DOMNodes struct {
	Nodes []*dom.Node
}

var templatePattern = regexp.MustCompile(`\{\{([\s\S]*?)\}\}`)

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
	timeout := env.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	vm := goja.New()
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
			return nil, fmt.Errorf("jsLib 执行失败: %w", libErr)
		}
	}
	value, runErr := vm.RunString(script)
	if runErr != nil {
		var stackErr *goja.StackOverflowError
		if errors.As(runErr, &stackErr) {
			return nil, fmt.Errorf("脚本递归或调用层级过深: %w", runErr)
		}
		return nil, fmt.Errorf("脚本执行失败: %w", runErr)
	}
	return bridge.unwrap(value), nil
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

	sourceObj := vm.NewObject()
	for k, v := range b.env.Source {
		_ = sourceObj.Set(k, v)
	}
	_ = sourceObj.Set("getVariable", func() string {
		if b.env.GetVar == nil {
			return ""
		}
		return b.env.GetVar()
	})
	_ = sourceObj.Set("setVariable", func(value string) {
		if b.env.SetVar != nil {
			b.env.SetVar(value)
		}
	})
	if url, ok := b.env.Source["bookSourceUrl"].(string); ok {
		_ = sourceObj.Set("getKey", func() string { return url })
	}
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

	javaObj := vm.NewObject()
	_ = javaObj.Set("ajax", func(call goja.FunctionCall) goja.Value {
		url := call.Argument(0).String()
		req := HTTPRequest{Method: "GET", URL: url}
		if len(call.Arguments) > 1 {
			b.applyRequestOptions(&req, call.Argument(1))
		}
		resp, err := b.doHTTP(req)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(resp.Body)
	})
	_ = javaObj.Set("connect", func(call goja.FunctionCall) goja.Value {
		url := call.Argument(0).String()
		req := HTTPRequest{Method: "GET", URL: url}
		if len(call.Arguments) > 1 {
			req.Headers = parseHeadersArgument(call.Argument(1), b.vm)
		}
		resp, err := b.doHTTP(req)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return b.responseObject(resp)
	})
	_ = javaObj.Set("get", func(call goja.FunctionCall) goja.Value {
		req := HTTPRequest{Method: "GET", URL: call.Argument(0).String()}
		if len(call.Arguments) > 1 {
			req.Headers = parseHeadersArgument(call.Argument(1), b.vm)
		}
		resp, err := b.doHTTP(req)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return b.responseObject(resp)
	})
	_ = javaObj.Set("post", func(call goja.FunctionCall) goja.Value {
		req := HTTPRequest{Method: "POST", URL: call.Argument(0).String(), Body: call.Argument(1).String()}
		if len(call.Arguments) > 2 {
			req.Headers = parseHeadersArgument(call.Argument(2), b.vm)
		}
		resp, err := b.doHTTP(req)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return b.responseObject(resp)
	})
	_ = javaObj.Set("log", func(value any) any {
		if b.env.Log != nil {
			b.env.Log(fmt.Sprint(value))
		}
		return value
	})
	vm.Set("java", javaObj)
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
	_ = obj.Set("body", func() string { return resp.Body })
	_ = obj.Set("url", func() string { return resp.URL })
	_ = obj.Set("code", func() int { return resp.Code })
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
	_ = obj.Set("toString", func() string { return resp.Body })
	return obj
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
	_ = obj.Set("text", func() string {
		parts := make([]string, 0, len(clone))
		for _, node := range clone {
			if text := node.Text(); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, " ")
	})
	_ = obj.Set("ownText", func() string {
		parts := make([]string, 0, len(clone))
		for _, node := range clone {
			if text := node.OwnText(); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, " ")
	})
	_ = obj.Set("attr", func(name string) string {
		for _, node := range clone {
			if value := node.Attr(name); value != "" {
				return value
			}
		}
		return ""
	})
	_ = obj.Set("absUrl", func(name string) string {
		for _, node := range clone {
			if value := node.AbsAttr(name); value != "" {
				return value
			}
		}
		return ""
	})
	_ = obj.Set("hasAttr", func(name string) bool {
		for _, node := range clone {
			if node.Attr(name) != "" {
				return true
			}
		}
		return false
	})
	_ = obj.Set("html", func() string {
		parts := make([]string, 0, len(clone))
		for _, node := range clone {
			parts = append(parts, node.InnerHTML())
		}
		return strings.Join(parts, "")
	})
	_ = obj.Set("outerHtml", func() string {
		parts := make([]string, 0, len(clone))
		for _, node := range clone {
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
		if len(clone) == 0 {
			return b.wrapNodes(nil)
		}
		return b.wrapNodes([]*dom.Node{clone[0]})
	})
	_ = obj.Set("last", func() goja.Value {
		if len(clone) == 0 {
			return b.wrapNodes(nil)
		}
		return b.wrapNodes([]*dom.Node{clone[len(clone)-1]})
	})
	_ = obj.Set("eq", func(index int) goja.Value {
		if index < 0 {
			index += len(clone)
		}
		if index < 0 || index >= len(clone) {
			return b.wrapNodes(nil)
		}
		return b.wrapNodes([]*dom.Node{clone[index]})
	})
	_ = obj.Set("toString", func() string {
		parts := make([]string, 0, len(clone))
		for _, node := range clone {
			parts = append(parts, node.Text())
		}
		return strings.Join(parts, " ")
	})
	return obj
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
	}
	return value.Export()
}
