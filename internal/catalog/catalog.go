package catalog

import (
	"strings"

	"legado-tui/internal/source"
	"legado-tui/internal/store"
)

type Entry struct {
	Source     *source.BookSource
	Origins    []source.Origin // empty for manually imported sources
	Manual     bool
	Enabled    bool
	Capability source.Capability
}

func (e Entry) OriginLabel() string {
	if e.Manual || len(e.Origins) == 0 {
		return "手动导入"
	}
	seen := map[string]bool{}
	var files []string
	for _, origin := range e.Origins {
		if !seen[origin.File] {
			seen[origin.File] = true
			files = append(files, origin.File)
		}
	}
	if len(files) == 0 {
		return "source 目录"
	}
	return "source/" + strings.Join(files, "、")
}

// Catalog is the merged view of the auto-scanned source directory, manually
// imported sources and persisted user state.
type Catalog struct {
	SourceDir string
	Entries   []Entry
	Issues    []source.Issue
}

func Load(st *store.Store, sourceDir string) (*Catalog, error) {
	scan := source.ScanDir(sourceDir)
	manual, err := st.ListManualSources()
	if err != nil {
		return nil, err
	}
	states, err := st.ListSourceStates()
	if err != nil {
		return nil, err
	}
	c := &Catalog{SourceDir: scan.Dir, Issues: append([]source.Issue(nil), scan.Issues...)}
	conflicts := map[string]bool{}
	for _, conflict := range scan.Conflicts {
		conflicts[conflict.URL] = true
	}
	byURL := map[string]int{}
	addEntry := func(src *source.BookSource, origins []source.Origin, manual bool) {
		if _, exists := byURL[src.BookSourceURL]; exists {
			return
		}
		state, ok := states[src.BookSourceURL]
		enabled := src.InitiallyEnabled()
		if ok && state.Enabled != nil {
			enabled = *state.Enabled
		}
		byURL[src.BookSourceURL] = len(c.Entries)
		c.Entries = append(c.Entries, Entry{
			Source: src, Origins: origins, Manual: manual, Enabled: enabled,
			Capability: source.AnalyzeCapability(src),
		})
	}
	for _, scanned := range scan.Sources {
		addEntry(scanned.Source, scanned.Origins, false)
	}
	for _, item := range manual {
		if item.Source == nil || conflicts[item.Source.BookSourceURL] {
			continue
		}
		addEntry(item.Source, nil, true)
	}
	return c, nil
}

func (c *Catalog) Find(sourceURL string) (Entry, bool) {
	for _, entry := range c.Entries {
		if entry.Source.BookSourceURL == sourceURL {
			return entry, true
		}
	}
	return Entry{}, false
}

// Searchable returns sources that are enabled and not statically known to be
// unsupported. Runtime failures are reported per source by the searcher.
func (c *Catalog) Searchable() []Entry {
	var out []Entry
	for _, entry := range c.Entries {
		if !entry.Enabled || entry.Capability.Level == source.SupportUnsupported {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func (c *Catalog) Counts() (total, enabled, unsupported int) {
	for _, entry := range c.Entries {
		total++
		if entry.Enabled {
			enabled++
		}
		if entry.Capability.Level == source.SupportUnsupported {
			unsupported++
		}
	}
	return
}
