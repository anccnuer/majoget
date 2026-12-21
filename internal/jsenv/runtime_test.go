package jsenv

import (
	"strings"
	"testing"
)

func evalJS(t *testing.T, script string) any {
	t.Helper()
	value, err := Eval(script, Env{})
	if err != nil {
		t.Fatalf("eval %q: %v", script, err)
	}
	return value
}

func TestCryptoDigestExtensions(t *testing.T) {
	if got := evalJS(t, `java.digestHex("abc", "MD5")`); got != "900150983cd24fb0d6963f7d28e17f72" {
		t.Fatalf("md5 digest = %v", got)
	}
	if got := evalJS(t, `java.digestHex("abc", "SHA-256")`); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("sha256 digest = %v", got)
	}
	if got := evalJS(t, `java.HMacHex("data", "key", "HmacSHA256")`); got == "" {
		t.Fatalf("hmac empty")
	}
	script := `
	var crypto = java.createSymmetricCrypto("AES/CBC/PKCS5Padding", "0123456789abcdef", "0123456789abcdef");
	var enc = crypto.encryptBase64("hello");
	var dec = crypto.decryptStr(enc);
	var enc2 = crypto.encryptHex("世界");
	JSON.stringify({enc: enc, dec: dec, dec2: crypto.decryptStr(enc2)});
	`
	if got := evalJS(t, script); got != `{"enc":"MOfLtxzZ0YgS4+5cPylFYw==","dec":"hello","dec2":"世界"}` {
		t.Fatalf("aes = %v", got)
	}
	legacy := `java.aesEncodeToBase64String("hello", "0123456789abcdef", "AES/CBC/PKCS5Padding", "0123456789abcdef")`
	enc := evalJS(t, legacy)
	if enc != "MOfLtxzZ0YgS4+5cPylFYw==" {
		t.Fatalf("legacy enc = %v", enc)
	}
	if got := evalJS(t, `java.aesDecodeToString("`+enc.(string)+`", "0123456789abcdef", "AES/CBC/PKCS5Padding", "0123456789abcdef")`); got != "hello" {
		t.Fatalf("legacy dec = %v", got)
	}
}

func TestURLAndEncodingExtensions(t *testing.T) {
	script := `
	var u = java.toURL("/search?q=测试&x=1", "https://example.com/base/");
	JSON.stringify({host: u.host, origin: u.origin, pathname: u.pathname, q: u.searchParams.q, enc: java.encodeURI("中文", "gbk")});
	`
	got := evalJS(t, script)
	text, _ := got.(string)
	if !strings.Contains(text, `"host":"example.com"`) || !strings.Contains(text, `"pathname":"/search"`) ||
		!strings.Contains(text, `"q":"测试"`) || !strings.Contains(text, `%D6%D0%CE%C4`) {
		t.Fatalf("url/encoding = %v", got)
	}
}

func TestResponseBodyIsCallableAndStringifiable(t *testing.T) {
	env := Env{HTTP: func(req HTTPRequest) (HTTPResponse, error) {
		return HTTPResponse{Code: 200, URL: "https://example.com/x", Body: `{"ok":true}`}, nil
	}}
	value, err := Eval(`var resp = java.connect("https://example.com/x"); var a = resp.body(); var b = String(resp.body); a + "|" + b;`, env)
	if err != nil {
		t.Fatal(err)
	}
	if value != `{"ok":true}|{"ok":true}` {
		t.Fatalf("response body bridge = %v", value)
	}
}
