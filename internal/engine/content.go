package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"legado-tui/internal/dom"
	"legado-tui/internal/rule"
)

const maxContentPages = 40

var imgTagPattern = regexp.MustCompile(`(?i)<img\b`)

// ChapterContent downloads and parses one chapter, including nextContentUrl
// pagination, subContent and the content replace rule.
func (s *Session) ChapterContent(ctx context.Context, book Book, chapter Chapter, nextChapterURL string) (Content, error) {
	contentRule := s.Source.RuleContent
	if contentRule == nil || strings.TrimSpace(contentRule.Content) == "" {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, chapter.URL, errors.New("书源未配置正文规则"))
	}
	if strings.TrimSpace(contentRule.WebJS) != "" {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, chapter.URL,
			&rule.UnsupportedError{Feature: "正文规则包含 webJs（需要浏览器）"})
	}
	if strings.TrimSpace(chapter.URL) == "" {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, "", errors.New("章节没有可下载的地址"))
	}
	if !isHTTPURL(chapter.URL) {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, chapter.URL, fmt.Errorf("章节地址不是 HTTP(S): %s", chapter.URL))
	}

	firstResponse, firstCtx, err := s.fetch(ctx, chapter.URL, chapter.URL, "", 1)
	if err != nil {
		return Content{}, wrapFetchError(StageContent, s.Source.BookSourceURL, chapter.URL, chapter.URL, err)
	}
	prepareContentContext(firstCtx, book, chapter, firstResponse.Body)

	firstFragment, titleOverride, err := s.extractContent(firstResponse.Body, firstResponse.URL, firstCtx, chapter.URL)
	if err != nil {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, firstResponse.URL, err)
	}
	result := Content{
		Pages: []ContentPage{{HTML: firstFragment, BaseURL: firstResponse.URL}},
		Title: titleOverride, URL: firstResponse.URL,
	}
	firstBody := firstResponse.Body
	firstPageCtx := firstCtx
	firstPageURL := firstResponse.URL

	currentBody := firstResponse.Body
	currentCtx := firstCtx
	currentURL := firstResponse.URL
	stopNext := canonicalPageURL(nextChapterURL)
	visited := map[string]bool{canonicalPageURL(chapter.URL): true, canonicalPageURL(firstResponse.URL): true}

	nextRule := strings.TrimSpace(contentRule.NextContentURL)
	pagesFetched := 1
	for nextRule != "" {
		if err := ctx.Err(); err != nil {
			return Content{}, err
		}
		values, nextErr := s.Rules.Strings(nextRule, currentBody, currentCtx)
		if nextErr != nil {
			return Content{}, stageErr(StageContent, s.Source.BookSourceURL, currentURL, fmt.Errorf("下一页正文规则: %w", nextErr))
		}
		nextURL := ""
		for _, value := range values {
			resolved := resolveReference(currentURL, value)
			if resolved == "" || !isHTTPURL(resolved) {
				continue
			}
			key := canonicalPageURL(resolved)
			if visited[key] || (stopNext != "" && key == stopNext) {
				continue
			}
			nextURL = resolved
			break
		}
		if nextURL == "" {
			break
		}
		if pagesFetched >= maxContentPages {
			return Content{}, stageErr(StageContent, s.Source.BookSourceURL, currentURL,
				fmt.Errorf("本章正文分页超过 %d 页上限，已停止以避免不完整正文", maxContentPages))
		}
		nextResponse, nextCtx, fetchErr := s.fetch(ctx, nextURL, currentURL, "", pagesFetched+1)
		if fetchErr != nil {
			return Content{}, wrapFetchError(StageContent, s.Source.BookSourceURL, nextURL, nextURL, fetchErr)
		}
		prepareContentContext(nextCtx, book, chapter, nextResponse.Body)
		fragment, _, extractErr := s.extractContent(nextResponse.Body, nextResponse.URL, nextCtx, chapter.URL)
		if extractErr != nil {
			return Content{}, stageErr(StageContent, s.Source.BookSourceURL, nextResponse.URL, extractErr)
		}
		result.Pages = append(result.Pages, ContentPage{HTML: fragment, BaseURL: nextResponse.URL})
		visited[canonicalPageURL(nextURL)] = true
		visited[canonicalPageURL(nextResponse.URL)] = true
		currentBody = nextResponse.Body
		currentCtx = nextCtx
		currentURL = nextResponse.URL
		result.URL = nextResponse.URL
		pagesFetched++
	}

	if strings.TrimSpace(contentRule.SubContent) != "" {
		subContent, subErr := s.Rules.String(contentRule.SubContent, firstBody, firstPageCtx)
		if subErr != nil {
			return Content{}, stageErr(StageContent, s.Source.BookSourceURL, firstPageURL, fmt.Errorf("副内容规则: %w", subErr))
		}
		if strings.TrimSpace(subContent) != "" {
			result.Pages = append(result.Pages, ContentPage{HTML: subContent, BaseURL: firstPageURL})
		}
	}

	if strings.TrimSpace(contentRule.ReplaceRegex) != "" {
		for i := range result.Pages {
			pageCtx := s.newRuleContext(ctx, result.Pages[i].BaseURL, "", 0)
			pageCtx.Book = bookObjectMap(book)
			pageCtx.Chapter = chapterObjectMap(chapter)
			pageCtx.Src = result.Pages[i].HTML
			replaced, replaceErr := s.Rules.String(contentRule.ReplaceRegex, result.Pages[i].HTML, pageCtx)
			if replaceErr != nil {
				return Content{}, stageErr(StageContent, s.Source.BookSourceURL, result.Pages[i].BaseURL, fmt.Errorf("正文替换规则: %w", replaceErr))
			}
			result.Pages[i].HTML = replaced
		}
	}

	html := result.HTML()
	if strings.TrimSpace(html) == "" ||
		(dom.ParagraphText(html, result.URL) == "" && !imgTagPattern.MatchString(html)) {
		return Content{}, stageErr(StageContent, s.Source.BookSourceURL, result.URL, ErrEmptyContent)
	}
	return result, nil
}

func prepareContentContext(rc *rule.Context, book Book, chapter Chapter, body string) {
	rc.Book = bookObjectMap(book)
	rc.Chapter = chapterObjectMap(chapter)
	rc.Src = body
}

func (s *Session) extractContent(body, pageURL string, rc *rule.Context, chapterURL string) (string, string, error) {
	contentRule := s.Source.RuleContent
	evalCtx := *rc
	evalCtx.Src = body
	evalCtx.BaseURL = pageURL
	evalCtx.Redirect = pageURL
	fragment, err := s.Rules.String(contentRule.Content, body, &evalCtx)
	if err != nil {
		return "", "", fmt.Errorf("正文规则: %w", err)
	}
	if strings.TrimSpace(fragment) == "" {
		return "", "", fmt.Errorf("正文规则未取到内容: %s", pageURL)
	}
	titleOverride := ""
	if strings.TrimSpace(contentRule.Title) != "" {
		title, titleErr := s.Rules.String(contentRule.Title, body, &evalCtx)
		if titleErr != nil {
			return "", "", fmt.Errorf("正文标题规则: %w", titleErr)
		}
		titleOverride = formatName(title)
	}
	return fragment, titleOverride, nil
}
