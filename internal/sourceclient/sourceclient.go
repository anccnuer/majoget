package sourceclient

import (
	"time"

	"legado-tui/internal/config"
	"legado-tui/internal/engine"
	"legado-tui/internal/netx"
	"legado-tui/internal/rule"
	"legado-tui/internal/source"
	"legado-tui/internal/store"
)

// Bundle owns a network client and an engine session for one source.
type Bundle struct {
	Session *engine.Session
	Client  *netx.Client
	store   *store.Store
}

func Open(src *source.BookSource, st *store.Store, settings config.Settings) (*Bundle, error) {
	state, err := st.GetSourceState(src.BookSourceURL)
	if err != nil {
		return nil, err
	}
	jar := netx.NewJar()
	jar.Load(state.Cookies)
	client, err := netx.NewClient(src.BookSourceURL, src.HeaderMap(), jar, netx.Config{
		Timeout:           time.Duration(settings.HTTPTimeoutSec) * time.Second,
		Proxy:             settings.Proxy,
		MaxBytes:          16 << 20,
		SourceConcurrency: settings.SourceConcurrency,
	})
	if err != nil {
		return nil, err
	}
	session := engine.NewSession(src, client, rule.New())
	session.SetVariable(state.Variable)
	session.SetSourceKV(state.SourceKV)
	return &Bundle{Session: session, Client: client, store: st}, nil
}

// Persist saves cookies and source variables changed during the last calls.
func (b *Bundle) Persist() {
	if b == nil || b.store == nil || b.Session == nil {
		return
	}
	_ = b.store.SaveCookies(b.Session.Source.BookSourceURL, b.Client.Jar().Records())
	_ = b.store.SaveVariable(b.Session.Source.BookSourceURL, b.Session.Variable())
	_ = b.store.SaveSourceKV(b.Session.Source.BookSourceURL, b.Session.SourceKV())
}

func (b *Bundle) Close() {
	if b != nil && b.Client != nil {
		b.Client.Close()
	}
}
