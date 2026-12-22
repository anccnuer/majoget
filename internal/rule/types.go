package rule

import (
	"sync"
	"time"

	"legado-tui/internal/jsenv"
	"legado-tui/internal/retrypolicy"
)

// UnsupportedError marks a rule feature that this client deliberately does
// not implement, as opposed to a malformed source or a transient failure.
type UnsupportedError struct {
	Feature string
}

func (e *UnsupportedError) Error() string {
	return "不支持的书源能力: " + e.Feature
}

func (e *UnsupportedError) FailureKind() retrypolicy.Kind {
	return retrypolicy.KindPermanent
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
	Vars       *Vars
	HTTP       func(jsenv.HTTPRequest) (jsenv.HTTPResponse, error)
	Log        func(string)
	JSLib      string
	Src        any
	ScriptTime time.Duration

	NextChapterURL string
	FromBookInfo   bool
	NoUnescape     bool
}

type Engine struct{}

func New() *Engine { return &Engine{} }

// Vars stores Legado-style rule variables in lookup order:
// chapter > book > ruleData > source key/value > source variable.
type Vars struct {
	mu        sync.Mutex
	Chapter   map[string]string
	Book      map[string]string
	Rule      map[string]string
	SourceKV  map[string]string
	SourceGet func() string
	SourceSet func(string)
}

func (v *Vars) lock()   { v.mu.Lock() }
func (v *Vars) unlock() { v.mu.Unlock() }

// Get resolves a variable using the same precedence as Legado's AnalyzeRule.
func (v *Vars) Get(key string) string {
	if v == nil {
		return ""
	}
	v.lock()
	defer v.unlock()
	if key == "bookName" {
		if name := lookupMap(v.Book, "name"); name != "" {
			return name
		}
	}
	if key == "title" {
		if title := lookupMap(v.Chapter, "title"); title != "" {
			return title
		}
		if title := lookupMap(v.Book, "title"); title != "" {
			return title
		}
	}
	if value := lookupMap(v.Chapter, key); value != "" {
		return value
	}
	if value := lookupMap(v.Book, key); value != "" {
		return value
	}
	if value := lookupMap(v.Rule, key); value != "" {
		return value
	}
	if value := lookupMap(v.SourceKV, key); value != "" {
		return value
	}
	if v.SourceGet != nil {
		return v.SourceGet()
	}
	return ""
}

func lookupMap(m map[string]string, key string) string {
	if m == nil {
		return ""
	}
	return m[key]
}

// Put writes a variable to the most specific active scope like Legado's
// AnalyzeRule.put: chapter, then book, then ruleData, then source cache.
func (v *Vars) Put(key, value string) string {
	if v == nil {
		return value
	}
	v.lock()
	defer v.unlock()
	switch {
	case v.Chapter != nil:
		v.Chapter[key] = value
	case v.Book != nil:
		v.Book[key] = value
	case v.Rule != nil:
		v.Rule[key] = value
	default:
		if v.SourceKV == nil {
			v.SourceKV = map[string]string{}
		}
		v.SourceKV[key] = value
	}
	return value
}

// GetSourceVariable returns the legacy single source variable string.
func (v *Vars) GetSourceVariable() string {
	if v == nil || v.SourceGet == nil {
		return ""
	}
	return v.SourceGet()
}

// SetSourceVariable updates the legacy single source variable string.
func (v *Vars) SetSourceVariable(value string) {
	if v != nil && v.SourceSet != nil {
		v.SourceSet(value)
	}
}

// GetSourceKV reads a keyed source-level cache entry.
func (v *Vars) GetSourceKV(key string) string {
	if v == nil {
		return ""
	}
	v.lock()
	defer v.unlock()
	return lookupMap(v.SourceKV, key)
}

// PutSourceKV writes a keyed source-level cache entry.
func (v *Vars) PutSourceKV(key, value string) string {
	if v == nil {
		return value
	}
	v.lock()
	defer v.unlock()
	if v.SourceKV == nil {
		v.SourceKV = map[string]string{}
	}
	v.SourceKV[key] = value
	return value
}

// SnapshotSourceKV returns a copy suitable for persistence.
func (v *Vars) SnapshotSourceKV() map[string]string {
	if v == nil {
		return nil
	}
	v.lock()
	defer v.unlock()
	out := make(map[string]string, len(v.SourceKV))
	for key, value := range v.SourceKV {
		out[key] = value
	}
	return out
}

func (ctx *Context) getVarValue(key string) string {
	if ctx == nil {
		return ""
	}
	if ctx.Vars != nil {
		return ctx.Vars.Get(key)
	}
	if ctx.GetVar != nil {
		return ctx.GetVar()
	}
	return ""
}

func (ctx *Context) putVarValue(key, value string) {
	if ctx == nil {
		return
	}
	if ctx.Vars != nil {
		ctx.Vars.Put(key, value)
		return
	}
	if ctx.SetVar != nil {
		ctx.SetVar(value)
	}
}
