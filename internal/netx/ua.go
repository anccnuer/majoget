package netx

import "math/rand/v2"

const defaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36"

var desktopUserAgents = []string{
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/123.0.0.0 Safari/537.36 Edg/123.0.0.0",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:125.0) Gecko/20100101 Firefox/125.0",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Safari/605.1.15",
	"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36",
}

func pickUserAgent() (string, int) {
	if len(desktopUserAgents) == 0 {
		return defaultUserAgent, 0
	}
	index := rand.IntN(len(desktopUserAgents))
	return desktopUserAgents[index], index
}

func (c *Client) initUserAgent(cfg Config) {
	explicitSourceUA := c.sourceHeaders.Get("User-Agent") != ""
	switch {
	case cfg.UserAgent != "":
		c.userAgent = cfg.UserAgent
		c.rotateUA = false
	case explicitSourceUA:
		c.userAgent = c.sourceHeaders.Get("User-Agent")
		c.rotateUA = false
	case cfg.RotateUA:
		ua, index := pickUserAgent()
		c.userAgent = ua
		c.uaIndex = index
		c.rotateUA = true
	default:
		c.userAgent = defaultUserAgent
		c.rotateUA = false
	}
}

// UserAgent returns the user agent currently attached to automatic requests.
func (c *Client) UserAgent() string {
	c.uaMu.Lock()
	defer c.uaMu.Unlock()
	return c.userAgent
}

// RotateUserAgent switches to the next UA in the desktop pool. It is a no-op
// when the caller or source explicitly fixed a User-Agent.
func (c *Client) RotateUserAgent() {
	c.uaMu.Lock()
	defer c.uaMu.Unlock()
	if !c.rotateUA || len(desktopUserAgents) == 0 {
		return
	}
	c.uaIndex = (c.uaIndex + 1) % len(desktopUserAgents)
	c.userAgent = desktopUserAgents[c.uaIndex]
}
