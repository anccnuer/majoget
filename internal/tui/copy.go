package tui

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	"github.com/atotto/clipboard"
)

// copyToClipboard writes text to the system clipboard and falls back to an
// OSC 52 escape sequence so copying still works over SSH or when no desktop
// clipboard helper is installed. OSC 52 is supported by most modern terminals.
func copyToClipboard(text string) error {
	if text == "" {
		return fmt.Errorf("没有可复制的内容")
	}
	if err := clipboard.WriteAll(text); err == nil {
		return nil
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	seq := "\x1b]52;c;" + encoded + "\x07"
	if _, err := os.Stdout.WriteString(seq); err != nil {
		return err
	}
	return nil
}

// copyValue copies a value and reports the outcome through the status line.
func (a *App) copyValue(label, value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		a.setNotice("warn", "没有可复制的"+label)
		return
	}
	copier := a.copyText
	if copier == nil {
		copier = copyToClipboard
	}
	if err := copier(value); err != nil {
		a.setNotice("err", "复制失败: "+err.Error())
		return
	}
	short := value
	if len([]rune(short)) > 80 {
		short = string([]rune(short)[:80]) + "…"
	}
	a.setNotice("ok", "已复制"+label+": "+short)
}
