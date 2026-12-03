# AgentTree

[English](README.md)

把多台電腦接在一起的節點畫布。每台電腦執行同一個小程式，透過 Tailscale 互相發現，並出現在彼此的畫布上。

**目前功能：**每台電腦會顯示即時負載（CPU、記憶體、GPU、VRAM）；可以檢視並操作電腦畫面、載入本機 LLM 推論引擎並以 API 分享、在任一台電腦的工作區執行 AI agent 與終端機，並以[插件](docs/plugins.md)擴充畫布。手機也能使用。後續方向請見[設計文件](docs/superpowers/specs/2026-11-10-agenttree-design.md)。

## 需求

- Windows x64，或 Linux x64／arm64（包含 Raspberry Pi）
- 已安裝 [Tailscale](https://tailscale.com/download)（選填，但若要直接自動連線跨網路電腦，建議於所有電腦登入同一個 Tailscale 帳號）
- 沒有登入 Tailscale 時，啟動等待頁也可直接點選「先以本機模式繼續」離線／單機使用，或改在畫布右上角「連線設定」設定 [Cloudflare](docs/cloudflare.md)（英文說明）。

## 安裝

在每台電腦執行一行指令，不需要系統管理員權限（或直接雙擊下載的執行檔 `agenttree.exe` / `agenttree` 即可自動安裝並啟動）。

Windows 正式發行版已內附遠端 GPU 視訊所需的 FFmpeg，不需要另行安裝或設定 PATH；被控端仍需相容 NVIDIA 驅動。詳見[遠端桌面操作](docs/remote-desktop.md)。

Windows（PowerShell）：

```powershell
irm https://raw.githubusercontent.com/ShiQu1218/AgentTree/main/scripts/install.ps1 | iex
```

Linux：

```sh
curl -fsSL https://raw.githubusercontent.com/ShiQu1218/AgentTree/main/scripts/install.sh | sh
```

腳本會下載程式、先驗證校驗碼檔案的發行簽章、再核對校驗碼（Linux 需要 `openssl` 3.0 以上），安裝到你的使用者帳號、設定登入時自動啟動，然後開啟畫布。更新時重新執行同一行指令即可。簽過章的校驗碼檔案寫明了它屬於哪個版本，所以腳本與 `agenttree update` 會拒絕比已安裝版本舊的發行版；若要刻意降版，腳本請設定 `AGENTTREE_ALLOW_DOWNGRADE=1`，或執行 `agenttree update --allow-downgrade`。

在 Linux 上，程式以 systemd 使用者服務執行，登出後會停止。沒有螢幕的電腦請執行一次 `loginctl enable-linger`，讓它持續執行。

## 使用

- 直接從開始選單／桌面捷徑啟動，或執行 `agenttree` / `agenttree open`，都會自動安裝或背景啟動服務並開啟瀏覽器畫布。
- 每台電腦安裝後幾秒內就會以節點出現。
- 在線上的電腦節點上點選**＋ 新增節點**（或直接點選／拖曳右側圓點）即可加入**負載**、**工作區**等節點；已安裝 AI 插件時可點選 **⚡ 一鍵建立 AI 助手** 自動建立並接好工作區、模型與終端機。
- 安裝、設定或撰寫插件（或交代 agent 去做），請看 [docs/plugins.md](docs/plugins.md)；可以直接請 agent 先讀這份文件。
- 在模型引擎設定好模型後可點選 **⚡ 立即啟用並載入模型**；在 AI 助手點選**開啟終端機**會自動啟動並打開終端機。
- 右上角**連線設定**可查看並複製本機 Machine ID，或圖形化設定選填的 Cloudflare 跨網段連線。
- 拖曳節點可移動位置，雙擊名稱可重新命名，選取後按 Delete 可刪除。
- 關機的電腦會留在畫布上並以灰色顯示，保留最後已知的節點。

## 手機（選用）

讓手機登入同一個 Tailscale 帳號即可開啟畫布：在電腦上開啟**連線設定**，掃描「在手機上開啟」下的 QR 碼，或輸入那裡顯示的網址（`http://<電腦>.<tailnet>.ts.net:<埠>/`）。在 iPhone 上加入主畫面後即可像 App 一樣全螢幕開啟，手機上不需安裝任何東西。

在 Android 上，因為網址是一般的 `http`，Chrome 的**加到主畫面**只會建立在瀏覽器中開啟的捷徑，不會成為全螢幕 App；Chrome 只會在 HTTPS 下安裝網頁 App。同樣的原因，手機上無法使用低延遲解碼，遠端螢幕會使用標準串流。

- 工具列的**節點**列出所有電腦與即時負載，點按節點即可前往。
- 終端機下方有按鍵列：Esc、Tab、Ctrl+C、方向鍵，以及可鎖定的 Ctrl 與 Alt。
- 遠端螢幕預設為**觸控：平移**，滑動會移動畫布；切換為**觸控：操作**後即可在遠端電腦上點按與拖曳，**下次點按為右鍵**可送出右鍵。
- 手機和其他遠端裝置一樣：**允許存取**、螢幕分享、系統管理員模式與 Cloudflare 只能在那台電腦本機的畫布上變更。

## 系統管理員模式（Windows，選用）

被控端聚焦在工作管理員或系統管理員終端機等提升權限的視窗時，Windows 會擋下遠端輸入。若也要控制這些視窗，請在那台電腦開啟系統管理員模式：

```sh
agenttree elevate     # 會跳出 UAC；之後 AgentTree 以系統管理員權限執行，登入時也以此方式啟動
agenttree unelevate   # 回到預設：不使用系統管理員權限
```

也可以在那台電腦本機畫布上電腦節點的**分享與存取**中切換，UAC 提示會出現在那台電腦上；其他電腦永遠無法替它開啟。此模式需要屬於 Administrators 群組的 Windows 帳號。AgentTree 會把登入時自動啟動的項目換成一個排程工作，在你的登入工作階段中以你完整的系統管理員權杖執行，因此設定檔、資料夾、Tailscale 與各種工具都不變，`install`／`update` 也會保留此模式。開啟期間 AgentTree 啟動的終端機與代理同樣具有系統管理員權限。

**安全性：**開啟系統管理員模式期間，請把你執行的每個程式都當成具有系統管理員權限。任何以你身分執行的程式都能用資料夾中的畫布 token 呼叫 AgentTree 的本機 API 開出提升權限的終端機，也能修改提升權限的 daemon 從你的 `PATH` 找到的工具（例如 `git`、`tailscale` 與各代理 CLI）。AgentTree 保護的是它自己的程式碼：你不需 UAC 提示就能啟動與結束的提升權限排程工作，執行的是 `%ProgramFiles%\AgentTree` 中只有系統管理員能修改的副本，提升權限的 daemon 也把 plugin 與內建的 ffmpeg 放在那裡，所以替換你設定檔資料夾中的檔案不會改變以提升權限執行的內容。`install` 與 `update` 會跳出 UAC 來更新這份副本，關閉此模式時會刪除這個資料夾，包括開啟期間安裝的 plugin。如果你是用舊版開啟此模式，請執行 `agenttree update`（或再執行一次 `agenttree elevate`）改用受保護的副本。安全桌面上的 UAC 提示仍無法遠端控制。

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
