# AgentTree

[English](README.md)

把多台電腦接在一起的節點畫布。每台電腦執行同一個小程式，透過 Tailscale 互相發現，並出現在彼此的畫布上。

**目前進度：第 1 階段。**畫布會顯示你的電腦與即時負載（CPU、記憶體、GPU、VRAM）。推論引擎、agent、終端與插件會在後續階段加入，詳見[設計文件](docs/superpowers/specs/2026-11-10-agenttree-design.md)。

## 需求

- Windows x64，或 Linux x64／arm64（包含 Raspberry Pi）
- 已安裝並登入 [Tailscale](https://tailscale.com/download)，所有電腦使用同一個 Tailscale 帳號

## 安裝

在每台電腦執行一行指令，不需要系統管理員權限。

Windows（PowerShell）：

```powershell
irm https://github.com/ShiQu1218/AgentTree/releases/latest/download/install.ps1 | iex
```

Linux：

```sh
curl -fsSL https://github.com/ShiQu1218/AgentTree/releases/latest/download/install.sh | sh
```

腳本會下載程式、核對發行版本的校驗碼、安裝到你的使用者帳號、設定登入時自動啟動，然後開啟畫布。更新時重新執行同一行指令即可。

在 Linux 上，程式以 systemd 使用者服務執行，登出後會停止。沒有螢幕的電腦請執行一次 `loginctl enable-linger`，讓它持續執行。

## 使用

- `agenttree open` 會在瀏覽器開啟畫布。
- 每台電腦安裝後幾秒內就會以節點出現。
- 從電腦節點的圓點拖曳到畫布空白處，選擇**負載**，即可查看那台電腦的 CPU、記憶體與 GPU。
- 拖曳節點可移動位置，雙擊名稱可重新命名，選取後按 Delete 可刪除。
- 關機的電腦會留在畫布上並以灰色顯示，保留最後已知的節點。

## 移除

```sh
agenttree uninstall
```

這會停止並移除程式。畫布資料保留在 `%APPDATA%\AgentTree`（Windows）或 `~/.config/agenttree`（Linux）；要一併清除請刪除該資料夾。

## 安全

AgentTree 只能透過 Tailscale 或本機存取，區域網路與網際網路都無法連線。只有 Tailscale 確認兩台電腦屬於同一個帳號時才會互相接受，因此登入你 Tailscale 帳號的每一台裝置都能檢視及修改你的畫布。在共用帳號上安裝前，請先閱讀[安全模型](docs/superpowers/specs/2026-11-10-agenttree-design.md#9-security-model)。

Tailscale 連不到的電腦可以改走 [Cloudflare](docs/cloudflare.md)（英文說明）。設定之後，你在 `cloudflare.json` 列出的電腦會和 Tailscale 裝置一樣受信任，而且 Cloudflare 讀得到經過它的流量。沒有 `cloudflare.json` 時，任何東西都無法經由 Cloudflare 連線。

## 從原始碼建置

需要 Go 1.27 與 Node.js 24。

```sh
cd web && npm ci && npm run build && cd ..
go build -o agenttree ./cmd/agenttree
```

測試：`go test -race ./...`，以及在 `web/` 內執行 `npm test` 與 `npx playwright test`。

## 授權

[GPL-3.0](LICENSE)
