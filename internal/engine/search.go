package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/dlclark/regexp2"

	"legado-tui/internal/dom"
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

	response, rc, err := s.fetch(ctx, s.Source.SearchURL, s.Source.BookSourceURL, key, 1)
	if err != nil {
		return nil, wrapFetchError(StageSearch, s.Source.BookSourceURL, "", s.Source.SearchURL, err)
	}
	rc.Src = response.Body
	body := response.Body

	if s.Source.BookURLPattern != "" {
		if pattern, compileErr := regexp2.Compile(s.Source.BookURLPattern, regexp2.None); compileErr == nil {
			if matched, _ := pattern.MatchString(response.URL); matched {
				book, parseErr := s.parseInfo(Book{BookURL: response.URL}, body, rc)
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
		book, parseErr := s.parseInfo(Book{BookURL: response.URL}, body, rc)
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
		book, parseErr := s.parseListItem(element, body, rc)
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

func (s *Session) parseListItem(element any, pageBody string, rc *rule.Context) (Book, error) {
	searchRule := s.Source.RuleSearch
	book := Book{
		SourceURL: s.Source.BookSourceURL, SourceName: s.Source.BookSourceName,
	}
	itemCtx := *rc
	itemCtx.Src = pageBody

	name, err := s.Rules.String(searchRule.Name, element, &itemCtx)
	if err != nil {
		return book, fmt.Errorf("书名规则: %w", err)
	}
	book.Name = formatName(name)
	if book.Name == "" {
		return book, nil
	}
	if book.Author, err = s.stringField(searchRule.Author, element, &itemCtx); err != nil {
		return book, fmt.Errorf("作者规则: %w", err)
	}
	book.Author = formatName(book.Author)
	if book.Intro, err = s.stringField(searchRule.Intro, element, &itemCtx); err != nil {
		return book, fmt.Errorf("简介规则: %w", err)
	}
	book.Intro = cleanIntro(book.Intro)
	if book.Kind, err = s.stringField(searchRule.Kind, element, &itemCtx); err != nil {
		return book, fmt.Errorf("分类规则: %w", err)
	}
	book.Kind = formatName(book.Kind)
	if book.LastChapter, err = s.stringField(searchRule.LastChapter, element, &itemCtx); err != nil {
		return book, fmt.Errorf("最新章节规则: %w", err)
	}
	if book.WordCount, err = s.stringField(searchRule.WordCount, element, &itemCtx); err != nil {
		return book, fmt.Errorf("字数规则: %w", err)
	}
	bookURL, err := s.firstStringField(searchRule.BookURL, element, &itemCtx)
	if err != nil {
		return book, fmt.Errorf("书籍链接规则: %w", err)
	}
	book.BookURL = resolveReference(rc.BaseURL, bookURL)
	coverURL, err := s.firstStringField(searchRule.CoverURL, element, &itemCtx)
	if err != nil {
		return book, fmt.Errorf("封面规则: %w", err)
	}
	book.CoverURL = resolveReference(rc.BaseURL, coverURL)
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

func cleanIntro(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.Contains(value, "<") && strings.Contains(value, ">") {
		value = dom.ParagraphText(value, "")
	}
	return strings.TrimSpace(value)
}

func reverseBooks(books []Book) {
	for i, j := 0, len(books)-1; i < j; i, j = i+1, j-1 {
		books[i], books[j] = books[j], books[i]
	}
}
