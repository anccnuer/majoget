package export

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"

	"golang.org/x/image/webp"
)

type normalizedImage struct {
	Data      []byte
	Ext       string
	MediaType string
	Width     int
	Height    int
}

// normalizeImage validates the actual bytes (never trusting Content-Type),
// enforces pixel limits, and converts WebP to PNG for older EPUB readers.
func normalizeImage(data []byte, maxBytes, maxPixels int64) (normalizedImage, error) {
	if len(data) == 0 {
		return normalizedImage{}, errors.New("图片为空")
	}
	if int64(len(data)) > maxBytes {
		return normalizedImage{}, fmt.Errorf("图片超过 %.1f MiB 限制", float64(maxBytes)/(1<<20))
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return normalizedImage{}, errors.New("图片格式不支持或文件已损坏")
	}
	if config.Width <= 0 || config.Height <= 0 {
		return normalizedImage{}, errors.New("图片尺寸无效")
	}
	if int64(config.Width)*int64(config.Height) > maxPixels {
		return normalizedImage{}, fmt.Errorf("图片尺寸 %dx%d 超过上限", config.Width, config.Height)
	}
	switch format {
	case "jpeg":
		return normalizedImage{Data: data, Ext: ".jpg", MediaType: "image/jpeg", Width: config.Width, Height: config.Height}, nil
	case "png":
		return normalizedImage{Data: data, Ext: ".png", MediaType: "image/png", Width: config.Width, Height: config.Height}, nil
	case "gif":
		return normalizedImage{Data: data, Ext: ".gif", MediaType: "image/gif", Width: config.Width, Height: config.Height}, nil
	case "webp":
		decoded, err := webp.Decode(bytes.NewReader(data))
		if err != nil {
			return normalizedImage{}, errors.New("WebP 图片解码失败")
		}
		var out bytes.Buffer
		if err := png.Encode(&out, decoded); err != nil {
			return normalizedImage{}, fmt.Errorf("WebP 转 PNG 失败: %w", err)
		}
		return normalizedImage{Data: out.Bytes(), Ext: ".png", MediaType: "image/png", Width: config.Width, Height: config.Height}, nil
	default:
		return normalizedImage{}, fmt.Errorf("不支持的图片格式 %q", format)
	}
}
