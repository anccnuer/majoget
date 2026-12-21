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
	var rc *rule.Context
	pageURL := prefetchedPageURL
	body := prefetchedBody
	if strings.TrimSpace(body) == "" {
		response, ruleCtx, err := s.fetch(ctx, seed.BookURL, seed.BookURL, "", 1)
		if err != nil {
			return seed, "", "", wrapFetchError(StageInfo, s.Source.BookSourceURL, seed.BookURL, seed.BookURL, err)
		}
		body = response.Body
		pageURL = response.URL
		rc = ruleCtx
	} else {
		if pageURL == "" {
			pageURL = seed.BookURL
		}
		rc = s.newRuleContext(ctx, pageURL, "", 0)
		rc.Redirect = pageURL
	}
	rc.Src = body
	book, err := s.parseInfo(seed, body, rc)
	if err != nil {
		return seed, body, pageURL, stageErr(StageInfo, s.Source.BookSourceURL, pageURL, err)
	}
	return book, body, pageURL, nil
}

// parseInfo applies ruleBookInfo to a page body. It does not fetch anything
// except when an init rule intentionally calls java.ajax.
func (s *Session) parseInfo(seed Book, body string, rc *rule.Context) (Book, error) {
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
	originalBody := body
	infoCtx := *rc
	infoCtx.Src = body

	infoRule := s.Source.RuleBookInfo
	if infoRule != nil && strings.TrimSpace(infoRule.Init) != "" {
		initialized, err := s.Rules.String(infoRule.Init, body, &infoCtx)
		if err != nil {
			return book, err
		}
		if strings.TrimSpace(initialized) != "" {
			body = initialized
		}
	}
	// The init rule may have changed the content available to later rules.
	parseCtx := infoCtx
	parseCtx.Src = originalBody

	if infoRule == nil {
		if strings.TrimSpace(book.TOCURL) == "" {
			book.TOCURL = rc.BaseURL
		}
		return book, nil
	}

	field := func(ruleText string, current string) (string, error) {
		if strings.TrimSpace(ruleText) == "" {
			return current, nil
		}
		value, err := s.Rules.String(ruleText, body, &parseCtx)
		if err != nil {
			return current, err
		}
		if strings.TrimSpace(value) == "" {
			return current, nil
		}
		return value, nil
	}

	if value, fieldErr := field(infoRule.Name, book.Name); fieldErr != nil {
		return book, fieldErr
	} else if formatted := formatName(value); formatted != "" {
		book.Name = formatted
	}
	if value, fieldErr := field(infoRule.Author, book.Author); fieldErr != nil {
		return book, fieldErr
	} else if formatted := formatName(value); formatted != "" {
		book.Author = formatted
	}
	if value, fieldErr := field(infoRule.Intro, book.Intro); fieldErr != nil {
		return book, fieldErr
	} else {
		book.Intro = cleanIntro(value)
	}
	if value, fieldErr := field(infoRule.Kind, book.Kind); fieldErr != nil {
		return book, fieldErr
	} else if formatted := formatName(value); formatted != "" {
		book.Kind = formatted
	}
	if value, fieldErr := field(infoRule.LastChapter, book.LastChapter); fieldErr != nil {
		return book, fieldErr
	} else if formatted := formatName(value); formatted != "" {
		book.LastChapter = formatted
	}
	if value, fieldErr := field(infoRule.WordCount, book.WordCount); fieldErr != nil {
		return book, fieldErr
	} else if strings.TrimSpace(value) != "" {
		book.WordCount = formatName(value)
	}
	if strings.TrimSpace(infoRule.CoverURL) != "" {
		value, fieldErr := s.Rules.FirstString(infoRule.CoverURL, body, &parseCtx)
		if fieldErr != nil {
			return book, fieldErr
		}
		if strings.TrimSpace(value) != "" {
			book.CoverURL = resolveReference(rc.BaseURL, value)
		}
	}
	tocURL := ""
	if strings.TrimSpace(infoRule.TOCURL) != "" {
		value, fieldErr := s.Rules.FirstString(infoRule.TOCURL, body, &parseCtx)
		if fieldErr != nil {
			return book, fieldErr
		}
		tocURL = value
	}
	if strings.TrimSpace(tocURL) != "" {
		book.TOCURL = resolveReference(rc.BaseURL, tocURL)
	} else if strings.TrimSpace(book.TOCURL) == "" {
		book.TOCURL = rc.BaseURL
	}
	return book, nil
}
