package source

import (
	"strings"
	"testing"
)

func TestLenientImportAndCapabilityMarkers(t *testing.T) {
	document := []byte(`[
		// comment before first source
		{
			"bookSourceUrl": "https://lenient.test",
			"bookSourceName": "宽松源",
			"bookSourceType": "0",
			"enabled": "true",
			"loginUrl": "https://lenient.test/login",
			"header": "{\"User-Agent\":\"ua\",}",
			"ruleSearch": [],
			"ruleBookInfo": {"name": "h1@text", "canReName": true,},
			"ruleToc": "{\"chapterList\":\"li\",\"chapterName\":\"text\",\"chapterUrl\":\"href\"}",
		},
		{
			"bookSourceUrl": "https://webview.test",
			"bookSourceName": "浏览器源",
			"searchUrl": "/s,{\"webView\":true}",
			"ruleSearch": {"bookList": ".item"},
		},
		{
			"bookSourceUrl": "https://logincheck.test",
			"bookSourceName": "登录校验源",
			"loginCheckJs": "if(!cookie.getCookie('x')) throw '登录'",
			"ruleSearch": {"bookList": ".item"},
		},
	]`)
	parsed, issues := ParseDocument(document)
	if len(issues) != 0 {
		t.Fatalf("issues = %#v", issues)
	}
	if len(parsed) != 3 {
		t.Fatalf("parsed = %d, want 3", len(parsed))
	}
	src := parsed[0].Source
	if src.BookSourceType != 0 || !src.InitiallyEnabled() || src.LoginURL == "" {
		t.Fatalf("source = %+v", src)
	}
	if string(src.RuleBookInfo.CanRename) != "true" {
		t.Fatalf("canReName = %q", src.RuleBookInfo.CanRename)
	}
	if headers := src.HeaderMap(); headers["User-Agent"] != "ua" {
		t.Fatalf("lenient header = %#v", headers)
	}
	if src.RuleTOC == nil || src.RuleTOC.ChapterList != "li" {
		t.Fatalf("string-encoded rule = %#v", src.RuleTOC)
	}
	capLogin := AnalyzeCapability(src)
	if capLogin.Level == SupportUnsupported {
		t.Fatalf("loginUrl should be soft, got %+v", capLogin)
	}
	if !strings.Contains(strings.Join(capLogin.Reasons, "；"), "登录入口") {
		t.Fatalf("login note missing: %#v", capLogin.Reasons)
	}
	if capBrowser := AnalyzeCapability(parsed[1].Source); capBrowser.Level != SupportUnsupported {
		t.Fatalf("webView source capability = %+v", capBrowser)
	}
	if capCheck := AnalyzeCapability(parsed[2].Source); capCheck.Level != SupportUnsupported {
		t.Fatalf("loginCheckJs source capability = %+v", capCheck)
	}
}

func TestHeaderMapJSScript(t *testing.T) {
	src := &BookSource{
		BookSourceURL:  "https://example.com",
		BookSourceName: "脚本头",
		Header:         `<js>JSON.stringify({"X-Test":"123","proxy":"http://p"})</js>`,
	}
	headers := src.HeaderMap()
	if headers["X-Test"] != "123" {
		t.Fatalf("header js = %#v", headers)
	}
}
