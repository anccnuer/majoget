package engine

import (
	"context"
	"errors"
	"strings"

	"legado-tui/internal/rule"
)

// BookInfo fetches and parses a detail page. When a prefetched body is given
// (for example from a direct-detail search) no network request is made.
func (s *Session) BookInfo(ctx context.Context, seed Book, prefetchedBody, prefetchedPageURL string) (Book, string, string, error) {
	if seed.SourceURL == "" {
		seed.SourceURL = s.Source.BookSourceURL
	}
	if seed.SourceName == "" {
		seed.SourceName = s.Source.BookSourceName
	}
	if strings.TrimSpace(seed.BookURL) == "" {
		return seed, "", "", stageErr(StageInfo, s.Source.BookSourceURL, "", errors.New("缺少书籍详情页地址"))
	}
	bookVars := s.bookVarsFor(seed)
	var rc *rule.Context
	pageURL := prefetchedPageURL
	body := prefetchedBody
	if strings.TrimSpace(body) == "" {
		response, ruleCtx, err := s.fetchPrepared(ctx, seed.BookURL, seed.BookURL, "", 1, func(rc *rule.Context) {
			rc.Vars.Book = bookVars
			rc.Book = s.bookObjectMap(seed, bookVars)
		})
		if err != nil {
			return seed, "", "", wrapFetchError(StageInfo, s.Source.BookSourceURL, seed.BookURL, seed.BookURL, err)
		}
		body = response.Body
		pageURL = response.URL
		rc = ruleCtx
		// Legado BookInfo uses the original book URL as baseUrl and the final
		// response URL as redirectUrl.
		rc.BaseURL = seed.BookURL
		rc.Redirect = response.URL
	} else {
		if pageURL == "" {
			pageURL = seed.BookURL
		}
		base := seed.BookURL
		if base == "" {
			base = pageURL
		}
		rc = s.newRuleContext(ctx, base, "", 0)
		rc.Redirect = pageURL
		rc.Vars.Book = bookVars
		rc.Book = s.bookObjectMap(seed, bookVars)
	}
	rc.Src = body
	book, err := s.parseInfo(seed, body, rc, true)
	if err != nil {
		return seed, body, pageURL, stageErr(StageInfo, s.Source.BookSourceURL, pageURL, err)
	}
	book.Variable = encodeVars(bookVars)
	s.rememberBookVars(book, bookVars)
	return book, body, pageURL, nil
}

// parseInfo applies ruleBookInfo to a page body. It does not fetch anything
// except when an init rule intentionally calls java.ajax.
func (s *Session) parseInfo(seed Book, body string, rc *rule.Context, canRename bool) (Book, error) {
	book := seed
	if book.SourceURL == "" {
		book.SourceURL = s.Source.BookSourceURL
	}
	if book.SourceName == "" {
		book.SourceName = s.Source.BookSourceName
	}
	if strings.TrimSpace(book.BookURL) == "" {
		book.BookURL = rc.BaseURL
	}
	if rc.Vars == nil {
		rc.Vars = &rule.Vars{}
	}
	if rc.Vars.Book == nil {
		rc.Vars.Book = decodeVars(book.Variable)
	}
	if rc.Book == nil {
		rc.Book = s.bookObjectMap(book, rc.Vars.Book)
	}

	var content any = body
	infoCtx := *rc
	infoCtx.Src = content

	infoRule := s.Source.RuleBookInfo
	if infoRule != nil && strings.TrimSpace(infoRule.Init) != "" {
		initialized, err := s.Rules.Element(infoRule.Init, content, &infoCtx)
		if err != nil {
			return book, err
		}
		if initialized != nil {
			if text, ok := initialized.(string); !ok || strings.TrimSpace(text) != "" {
				content = initialized
			}
		}
	}
	// The init rule may have changed the content available to later rules.
	parseCtx := *rc
	parseCtx.Src = content

	if infoRule == nil {
		if strings.TrimSpace(book.TOCURL) == "" {
			book.TOCURL = rc.BaseURL
		}
		book.Variable = encodeVars(rc.Vars.Book)
		return book, nil
	}

	field := func(ruleText string, current string) (string, error) {
		if strings.TrimSpace(ruleText) == "" {
			return current, nil
		}
		value, err := s.Rules.String(ruleText, content, &parseCtx)
		if err != nil {
			return current, err
		}
		if strings.TrimSpace(value) == "" {
			return current, nil
		}
		return value, nil
	}

	mCanRename := canRename && strings.TrimSpace(string(infoRule.CanRename)) != ""
	if value, fieldErr := field(infoRule.Name, book.Name); fieldErr != nil {
		return book, fieldErr
	} else if formatted := formatName(value); formatted != "" && (mCanRename || strings.TrimSpace(book.Name) == "") {
		book.Name = formatted
	}
	s.updateBookObject(rc.Book, book)
	if value, fieldErr := field(infoRule.Author, book.Author); fieldErr != nil {
		return book, fieldErr
	} else if formatted := formatAuthor(value); formatted != "" && (mCanRename || strings.TrimSpace(book.Author) == "") {
		book.Author = formatted
	}
	s.updateBookObject(rc.Book, book)
	if value, fieldErr := field(infoRule.Intro, book.Intro); fieldErr != nil {
		return book, fieldErr
	} else {
		book.Intro = cleanIntro(value)
	}
	s.updateBookObject(rc.Book, book)
	if value, fieldErr := field(infoRule.Kind, book.Kind); fieldErr != nil {
		return book, fieldErr
	} else if formatted := formatName(value); formatted != "" {
		book.Kind = formatted
	}
	s.updateBookObject(rc.Book, book)
	if value, fieldErr := field(infoRule.LastChapter, book.LastChapter); fieldErr != nil {
		return book, fieldErr
	} else if formatted := formatName(value); formatted != "" {
		book.LastChapter = formatted
	}
	s.updateBookObject(rc.Book, book)
	if value, fieldErr := field(infoRule.WordCount, book.WordCount); fieldErr != nil {
		return book, fieldErr
	} else if strings.TrimSpace(value) != "" {
		book.WordCount = formatName(value)
	}
	s.updateBookObject(rc.Book, book)
	if strings.TrimSpace(infoRule.CoverURL) != "" {
		value, fieldErr := s.Rules.FirstString(infoRule.CoverURL, content, &parseCtx)
		if fieldErr != nil {
			return book, fieldErr
		}
		if strings.TrimSpace(value) != "" {
			book.CoverURL = resolveReference(rc.Redirect, value)
			if book.CoverURL == "" {
				book.CoverURL = resolveReference(rc.BaseURL, value)
			}
		}
	}
	tocURL := ""
	if strings.TrimSpace(infoRule.TOCURL) != "" {
		value, fieldErr := s.Rules.FirstString(infoRule.TOCURL, content, &parseCtx)
		if fieldErr != nil {
			return book, fieldErr
		}
		tocURL = value
	}
	if strings.TrimSpace(tocURL) != "" {
		book.TOCURL = resolveReference(rc.Redirect, tocURL)
		if book.TOCURL == "" {
			book.TOCURL = resolveReference(rc.BaseURL, tocURL)
		}
	} else if strings.TrimSpace(book.TOCURL) == "" {
		book.TOCURL = rc.BaseURL
	}
	s.updateBookObject(rc.Book, book)
	book.Variable = encodeVars(rc.Vars.Book)
	return book, nil
}
