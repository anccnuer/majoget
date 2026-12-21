package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/dlclark/regexp2"

	"legado-tui/internal/rule"
	"legado-tui/internal/source"
)

// Search queries the book source with a keyword. A failed source is returned
// as an error; an empty result set is not an error.
func (s *Session) Search(ctx context.Context, key string) ([]Book, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, stageErr(StageSearch, s.Source.BookSourceURL, "", errors.New("搜索关键词不能为空"))
	}
	if capability := source.AnalyzeCapability(s.Source); capability.Level == source.SupportUnsupported {
		return nil, stageErr(StageSearch, s.Source.BookSourceURL, "", &rule.UnsupportedError{Feature: strings.Join(capability.Reasons, "；")})
	}
	searchRule := s.Source.RuleSearch
	if strings.TrimSpace(s.Source.SearchURL) == "" || searchRule == nil {
		return nil, stageErr(StageSearch, s.Source.BookSourceURL, "", errors.New("书源未配置搜索地址或搜索规则"))
	}

	searchVars := map[string]string{}
	response, rc, err := s.fetchPrepared(ctx, s.Source.SearchURL, s.Source.BookSourceURL, key, 1, func(rc *rule.Context) {
		rc.Vars.Rule = searchVars
	})
	if err != nil {
		return nil, wrapFetchError(StageSearch, s.Source.BookSourceURL, "", s.Source.SearchURL, err)
	}
	// Legado's BookList uses the final response URL as both baseUrl and
	// redirectUrl for search result parsing.
	rc.BaseURL = response.URL
	rc.Redirect = response.URL
	rc.Src = response.Body
	body := response.Body

	if s.Source.BookURLPattern != "" {
		if pattern, compileErr := compileFullMatch(s.Source.BookURLPattern); compileErr == nil {
			if matched, _ := pattern.MatchString(response.URL); matched {
				// Direct detail search has a fresh SearchBook variable seeded
				// from the search ruleData variable.
				seed := Book{BookURL: response.URL, Variable: encodeVars(searchVars)}
				directCtx := *rc
				directCtx.Vars = cloneVarsWithBook(rc.Vars, searchVars, seed.Variable)
				directCtx.Book = s.bookObjectMap(seed, directCtx.Vars.Book)
				book, parseErr := s.parseInfo(seed, body, &directCtx, false)
				if parseErr != nil {
					return nil, stageErr(StageSearch, s.Source.BookSourceURL, response.URL, parseErr)
				}
				if strings.TrimSpace(book.Name) != "" {
					return []Book{book}, nil
				}
				return []Book{}, nil
			}
		}
	}

	listRule := strings.TrimSpace(searchRule.BookList)
	reverse := false
	if strings.HasPrefix(listRule, "-") {
		reverse = true
		listRule = strings.TrimSpace(listRule[1:])
	}
	if strings.HasPrefix(listRule, "+") {
		listRule = strings.TrimSpace(listRule[1:])
	}
	elements, err := s.Rules.Elements(listRule, body, rc)
	if err != nil {
		return nil, stageErr(StageSearch, s.Source.BookSourceURL, response.URL, err)
	}
	if len(elements) == 0 && s.Source.BookURLPattern == "" {
		seed := Book{BookURL: response.URL, Variable: encodeVars(searchVars)}
		directCtx := *rc
		directCtx.Vars = cloneVarsWithBook(rc.Vars, searchVars, seed.Variable)
		directCtx.Book = s.bookObjectMap(seed, directCtx.Vars.Book)
		book, parseErr := s.parseInfo(seed, body, &directCtx, false)
		if parseErr != nil {
			return nil, stageErr(StageSearch, s.Source.BookSourceURL, response.URL, parseErr)
		}
		if strings.TrimSpace(book.Name) != "" {
			return []Book{book}, nil
		}
		return []Book{}, nil
	}

	books := make([]Book, 0, len(elements))
	seen := map[string]bool{}
	for _, element := range elements {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		book, parseErr := s.parseListItem(element, body, rc, searchVars)
		if parseErr != nil {
			return nil, stageErr(StageSearch, s.Source.BookSourceURL, response.URL, parseErr)
		}
		if strings.TrimSpace(book.Name) == "" || strings.TrimSpace(book.BookURL) == "" {
			continue
		}
		dedupeKey := book.BookURL + "\x00" + book.Name
		if seen[dedupeKey] {
			continue
		}
		seen[dedupeKey] = true
		books = append(books, book)
	}
	if reverse {
		reverseBooks(books)
	}
	if len(elements) > 0 && len(books) == 0 {
		return nil, stageErr(StageSearch, s.Source.BookSourceURL, response.URL, ErrEmptySearch)
	}
	return books, nil
}

func cloneVarsWithBook(base *rule.Vars, seed map[string]string, existing string) *rule.Vars {
	bookVars := map[string]string{}
	if existing != "" {
		for key, value := range decodeVars(existing) {
			bookVars[key] = value
		}
	} else {
		for key, value := range seed {
			bookVars[key] = value
		}
	}
	out := &rule.Vars{Book: bookVars}
	if base != nil {
		out.SourceKV = base.SourceKV
		out.SourceGet = base.SourceGet
		out.SourceSet = base.SourceSet
	}
	return out
}

func compileFullMatch(pattern string) (*regexp2.Regexp, error) {
	re, err := regexp2.Compile("^(?:"+pattern+")$", regexp2.None)
	if err != nil {
		return nil, err
	}
	re.MatchTimeout = ruleRegexTimeout
	return re, nil
}

func (s *Session) parseListItem(element any, pageBody string, rc *rule.Context, searchVars map[string]string) (Book, error) {
	searchRule := s.Source.RuleSearch
	book := Book{
		SourceURL: s.Source.BookSourceURL, SourceName: s.Source.BookSourceName,
	}
	itemVars := map[string]string{}
	for key, value := range searchVars {
		itemVars[key] = value
	}
	itemVarsCtx := &rule.Vars{Book: itemVars}
	if rc.Vars != nil {
		itemVarsCtx.SourceKV = rc.Vars.SourceKV
		itemVarsCtx.SourceGet = rc.Vars.SourceGet
		itemVarsCtx.SourceSet = rc.Vars.SourceSet
	}
	itemCtx := *rc
	// Legado calls setContent(item) for every search result item, so scripts
	// see the item node as src, not the whole search page.
	itemCtx.Src = element
	itemCtx.Vars = itemVarsCtx
	itemCtx.Book = s.bookObjectMap(book, itemVars)
	_ = pageBody

	name, err := s.Rules.String(searchRule.Name, element, &itemCtx)
	if err != nil {
		return book, fmt.Errorf("书名规则: %w", err)
	}
	book.Name = formatName(name)
	if book.Name == "" {
		return book, nil
	}
	s.updateBookObject(itemCtx.Book, book)
	if book.Author, err = s.stringField(searchRule.Author, element, &itemCtx); err != nil {
		return book, fmt.Errorf("作者规则: %w", err)
	}
	book.Author = formatAuthor(book.Author)
	s.updateBookObject(itemCtx.Book, book)
	if book.Intro, err = s.stringField(searchRule.Intro, element, &itemCtx); err != nil {
		return book, fmt.Errorf("简介规则: %w", err)
	}
	book.Intro = cleanIntro(book.Intro)
	s.updateBookObject(itemCtx.Book, book)
	if book.Kind, err = s.stringField(searchRule.Kind, element, &itemCtx); err != nil {
		return book, fmt.Errorf("分类规则: %w", err)
	}
	book.Kind = formatName(book.Kind)
	s.updateBookObject(itemCtx.Book, book)
	if book.LastChapter, err = s.stringField(searchRule.LastChapter, element, &itemCtx); err != nil {
		return book, fmt.Errorf("最新章节规则: %w", err)
	}
	s.updateBookObject(itemCtx.Book, book)
	if book.WordCount, err = s.stringField(searchRule.WordCount, element, &itemCtx); err != nil {
		return book, fmt.Errorf("字数规则: %w", err)
	}
	s.updateBookObject(itemCtx.Book, book)
	bookURL, err := s.firstStringField(searchRule.BookURL, element, &itemCtx)
	if err != nil {
		return book, fmt.Errorf("书籍链接规则: %w", err)
	}
	if strings.TrimSpace(bookURL) == "" {
		bookURL = rc.BaseURL
	}
	book.BookURL = resolveReference(rc.Redirect, bookURL)
	coverURL, err := s.firstStringField(searchRule.CoverURL, element, &itemCtx)
	if err != nil {
		return book, fmt.Errorf("封面规则: %w", err)
	}
	book.CoverURL = resolveReference(rc.Redirect, coverURL)
	book.Variable = encodeVars(itemVars)
	return book, nil
}

func (s *Session) stringField(ruleText string, input any, rc *rule.Context) (string, error) {
	if strings.TrimSpace(ruleText) == "" {
		return "", nil
	}
	return s.Rules.String(ruleText, input, rc)
}

func (s *Session) firstStringField(ruleText string, input any, rc *rule.Context) (string, error) {
	if strings.TrimSpace(ruleText) == "" {
		return "", nil
	}
	return s.Rules.FirstString(ruleText, input, rc)
}

var (
	introEscapedBreak = regexp.MustCompile(`\\r\\n|\\n|\\r`)
	introNbsp         = regexp.MustCompile(`(?:&nbsp;)+`)
	introEsp          = regexp.MustCompile(`(?:&ensp;|&emsp;)`)
	introNoPrint      = regexp.MustCompile(`&thinsp;|&zwnj;|&zwj;|\x{2009}|\x{200C}|\x{200D}`)
	introWrapHTML     = regexp.MustCompile(`(?i)</?(?:div|p|br|hr|h\d|article|dd|dl)[^>]*>`)
	introComment      = regexp.MustCompile(`(?s)<!--[^>]*-->`)
	introOtherHTML    = regexp.MustCompile(`(?i)</?[a-zA-Z]+[ >][^<>]*>`)
	introIndent1      = regexp.MustCompile(`\s*\n+\s*`)
	introIndent2      = regexp.MustCompile(`^[\n\s]+`)
	introLast         = regexp.MustCompile(`[\n\s]+$`)
)

func cleanIntro(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if strings.HasPrefix(trimmed, "<usehtml>") || strings.HasPrefix(trimmed, "<md>") || strings.HasPrefix(trimmed, "<useweb>") {
		return trimmed
	}
	value = introEscapedBreak.ReplaceAllString(value, "\n")
	value = introNbsp.ReplaceAllString(value, " ")
	value = introEsp.ReplaceAllString(value, " ")
	value = introNoPrint.ReplaceAllString(value, "")
	value = introWrapHTML.ReplaceAllString(value, "\n")
	value = introComment.ReplaceAllString(value, "")
	value = introOtherHTML.ReplaceAllString(value, "")
	value = introIndent1.ReplaceAllString(value, "\n")
	value = introIndent2.ReplaceAllString(value, "")
	value = introLast.ReplaceAllString(value, "")
	return value
}

func reverseBooks(books []Book) {
	for i, j := 0, len(books)-1; i < j; i, j = i+1, j-1 {
		books[i], books[j] = books[j], books[i]
	}
}
