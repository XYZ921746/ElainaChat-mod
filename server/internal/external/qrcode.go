package external

import (
	"encoding/base64"

	qrcode "github.com/skip2/go-qrcode"
)

// qrDataURL 把一段文本编码成二维码，返回可直接塞进 <img src> 的 data URL。
//
// 为什么放服务端：扫码登录是微信 iLink 的唯一登录方式，而登录凭据（bot_token）由服务端
// 持有；把原始二维码内容交给页面再让页面找库渲染，等于把「渲染二维码」这件纯展示的事
// 拆到两个进程里各管一半。这里一次产出 PNG，页面只负责显示。
func qrDataURL(content string) (string, error) {
	png, err := qrcode.Encode(content, qrcode.Medium, 320)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), nil
}
