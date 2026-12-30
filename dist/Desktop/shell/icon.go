package main

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
)

// loadIconPNG 给 MyGo 的窗口与托盘准备 PNG 图标：shell.json 的 icon 是 Windows 包用的 .ico，
// 这里优先从随包前端图标降采样，缺文件时返回 nil（不创建托盘图标，不影响窗口）。
func loadIconPNG(appDir, baseDir, iconName string) []byte {
	candidates := make([]string, 0, 3)
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(iconName)), ".png") {
		candidates = append(candidates, filepath.Join(baseDir, iconName))
	}
	candidates = append(candidates,
		filepath.Join(appDir, "web", "icons", "icon-512.png"),
		filepath.Join(baseDir, "icon.png"),
	)
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if out, err := downscalePNG(raw, 64); err == nil {
			return out
		}
	}
	return nil
}

func downscalePNG(raw []byte, size int) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	sb := src.Bounds()
	if sb.Dx() <= 0 || sb.Dy() <= 0 {
		return nil, errors.New("empty icon")
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			sx := sb.Min.X + x*sb.Dx()/size
			sy := sb.Min.Y + y*sb.Dy()/size
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
