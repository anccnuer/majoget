package rule

import (
	"time"

	"legado-tui/internal/jsenv"
)

// UnsupportedError marks a rule feature that this client deliberately does
// not implement, as opposed to a malformed source or a transient failure.
type UnsupportedError struct {
	Feature string
}

func (e *UnsupportedError) Error() string {
	return "不支持的书源能力: " + e.Feature
}

// Context carries per-operation values available to rules and scripts.
type Context struct {
	BaseURL    string
	Redirect   string
	Key        string
	Page       int
	Book       map[string]any
	Chapter    map[string]any
	Source     map[string]any
	GetVar     func() string
	SetVar     func(string)
	HTTP       func(jsenv.HTTPRequest) (jsenv.HTTPResponse, error)
	Log        func(string)
	JSLib      string
	Src        any
	ScriptTime time.Duration
}

type Engine struct{}

func New() *Engine { return &Engine{} }
