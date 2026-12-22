package engine

import (
	"fmt"

	"legado-tui/internal/retrypolicy"
)

// annotateBodyError turns parsing/extraction failures into actionable kinds.
// If the response body looks like an anti-bot verification page, the client is
// told to cool down the host and rotate its User-Agent.
func (s *Session) annotateBodyError(pageURL, body string, err error) error {
	if err == nil {
		return nil
	}
	if retrypolicy.LooksLikeChallenge(body) {
		if s != nil && s.Client != nil {
			s.Client.ReportBlocked(pageURL)
		}
		return retrypolicy.WithKind(retrypolicy.KindBlocked, fmt.Errorf("疑似遇到反爬验证页: %w", err))
	}
	if retrypolicy.Classify(err) == retrypolicy.KindUnknown {
		return retrypolicy.WithKind(retrypolicy.KindPermanent, err)
	}
	return err
}

// annotateEmptyBodyError classifies an empty result as blocked when the page
// is an anti-bot challenge, otherwise as retryable content failure.
func (s *Session) annotateEmptyBodyError(pageURL, body string, err error) error {
	if err == nil {
		return nil
	}
	if retrypolicy.LooksLikeChallenge(body) {
		if s != nil && s.Client != nil {
			s.Client.ReportBlocked(pageURL)
		}
		return retrypolicy.WithKind(retrypolicy.KindBlocked, fmt.Errorf("疑似遇到反爬验证页: %w", err))
	}
	if kind := retrypolicy.Classify(err); kind == retrypolicy.KindUnknown || kind == retrypolicy.KindContent {
		return retrypolicy.WithKind(retrypolicy.KindContent, err)
	}
	return err
}
