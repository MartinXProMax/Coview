package main

import (
	"errors"
	"net"
	"strings"
)

// Plain-Chinese reasons for the ways connecting can fail, each with what to try next.

// explainDial says why the room at host could not be reached.
func explainDial(host string, err error) string {
	tailscale := ""
	if ip := net.ParseIP(host); ip != nil && tailnet.Contains(ip) {
		tailscale = "这是 Tailscale 地址：确认两台电脑的 Tailscale 都已登录，并且在同一个 tailnet 里。"
	}
	var dnsErr *net.DNSError
	var netErr net.Error
	switch {
	case errors.As(err, &dnsErr):
		return "找不到“" + host + "”这台电脑：检查名字有没有拼错，或者改填对方的 IP 地址。"
	case errors.Is(err, errRefused):
		return host + " 上没有开着的房间：确认房主已经创建了房间，而且 CoView 还开着。"
	case errors.Is(err, errNetUnreach), errors.Is(err, errHostUnreach):
		return "这台电脑到不了 " + host + "：两台电脑不在同一个局域网，也不在同一个 Tailscale 网络里。" + tailscale
	case errors.As(err, &netErr) && netErr.Timeout():
		return "连不上 " + host + "：地址不对，或者被房主电脑的防火墙挡住了。" + tailscale
	}
	return "连不上房间：" + err.Error()
}

// viewerReasons maps Moonlight's (English) reasons for giving up to what a viewer can do about it.
// Checked in order; a reason not listed is shown as Moonlight wrote it.
var viewerReasons = []struct{ match, say string }{
	{"Check your firewall", "和共享者建立串流失败：多半是共享者电脑的防火墙挡住了串流端口。"},
	{"Failed to connect to", "30 秒内连不上共享者的电脑：可能被对方的防火墙挡住，或者两台电脑之间网络不通。"},
	{"Failed to find application", "共享者那边还没准备好。"},
	{"No video received from host", "收不到共享者的画面：多半是对方的防火墙挡住了串流端口（UDP）。"},
	{"isn't performing well", "网络太慢，画面跟不上。"},
	{"Something went wrong on your host PC", "共享者那边启动串流时出错了。"},
	{"fatal video encoding error", "共享者的显卡编码出错了。"},
	{"Connection terminated", "连接中断了：网络断开，或者共享者那边出了问题。"},
}

func explainViewer(msg string) string {
	for _, r := range viewerReasons {
		if strings.Contains(msg, r.match) {
			return r.say
		}
	}
	return msg
}
