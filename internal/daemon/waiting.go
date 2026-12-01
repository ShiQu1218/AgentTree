package daemon

import (
	"fmt"
	"html"

	"github.com/ShiQu1218/AgentTree/internal/tailnet"
)

// waitingCSP lets the waiting page style itself and post its one form, nothing else.
const waitingCSP = "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'"

// waitingAdvice says, in English and Traditional Chinese, what to do about Tailscale.
func waitingAdvice(cause string) (en, zh string) {
	switch cause {
	case tailnet.CauseNotInstalled:
		return "Tailscale is not installed. Install it from https://tailscale.com/download and sign in.",
			"尚未安裝 Tailscale。請從 https://tailscale.com/download 下載安裝並登入。"
	case tailnet.CauseStopped:
		return "Tailscale is turned off. Open Tailscale and connect.",
			"Tailscale 目前已關閉。請開啟 Tailscale 並連線。"
	case tailnet.CauseSignedOut:
		return "Tailscale is signed out. Open Tailscale and sign in.",
			"Tailscale 尚未登入。請開啟 Tailscale 並登入。"
	case tailnet.CauseStarting:
		return "Tailscale is starting. This page continues by itself in a moment.",
			"Tailscale 正在啟動，稍候此頁面會自動繼續。"
	}
	return "Tailscale is not reachable. Make sure it is installed, running and signed in.",
		"無法連線到 Tailscale。請確認已安裝、正在執行並已登入。"
}

// waitingPage is shown until Tailscale answers; the page reloads itself every few seconds.
func waitingPage(reason, cause string) string {
	en, zh := waitingAdvice(cause)
	return fmt.Sprintf(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="color-scheme" content="light dark"><title>Waiting for Tailscale</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:40rem;margin:12vh auto;padding:0 1.25rem}h1{font-size:1.5rem;margin:0 0 1rem}p{margin:.5rem 0}.detail{color:GrayText;font-size:.85rem}button{font:inherit;padding:.5rem 1rem;margin:1rem 0;cursor:pointer}</style>
<h1>Waiting for Tailscale</h1>
<p>%s</p>
<p lang="zh-Hant">%s</p>
<p>AgentTree continues by itself once Tailscale is connected. You can also start now on this computer alone.<br><span lang="zh-Hant">Tailscale 連線後會自動繼續；也可以先以單機模式開始。</span></p>
<form method="post" action="/api/v1/local/standalone"><button type="submit">Continue without Tailscale / 先以單機模式開始</button></form>
<p class="detail">The local-mode machine ID changes to the Tailscale ID once you sign in to Tailscale. <span lang="zh-Hant">單機模式的 Machine ID 會在之後登入 Tailscale 時改為 Tailscale 的 ID。</span></p>
<p class="detail">%s</p>`, html.EscapeString(en), html.EscapeString(zh), html.EscapeString(reason))
}
