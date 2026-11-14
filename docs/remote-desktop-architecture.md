# AgentTree 遠端桌面架構與派工

日期：2026-11-14；基準：`8f35db2`。本文件保留最初設計與派工規劃；功能實作與自動化驗證已完成，跨實體機器與 RustDesk 手感對照尚未驗收。已交付行為見 [操作文件](remote-desktop.md)，GPU 後續改動及測量見 [4K60](remote-desktop-4k60.md) 與 [低延遲驗證](remote-desktop-latency.md)。

## 1. 目標與範圍

在既有 Computer → Screen 視窗提供接近 RustDesk 的滑鼠、鍵盤、焦點、縮放及雙向純文字剪貼簿操作。保留既有節點、連線、身分驗證與唯讀相容性，不導入另一套帳號或遠端桌面服務。

被控端先沿用目前唯一有畫面擷取的 Windows；這是實作基線，不是已獲確認的永久平台範圍。macOS/Linux 維持 supported=false；後續原生實作放在相同套件的 build-tag 檔案，不以 stub 宣稱支援。控制端是 AgentTree 的瀏覽器畫布。

必要體驗：左/中/右鍵、雙擊、拖曳、垂直/水平滾輪、組合鍵、按住與放開、中文組字完成後送出、符合視窗/原始大小/全螢幕、明確的唯讀/控制狀態、雙向文字複製貼上。圖片、檔案、聲音、多螢幕選擇、登入畫面、UAC 安全桌面與無人值守提權不列入第一版。

不保證瀏覽器可攔截 Alt+Tab、Win、Ctrl+Alt+Del 等系統保留組合鍵；不能攔截的操作需明確標示，只有原生端確實能安全執行的按鍵才提供工具列按鈕。不得假造可用功能。

## 2. 現況與資料流

- `internal/screen`：Windows 主螢幕 GDI 擷取，每秒 5 張 JPEG，最長邊 1920；多位觀看者共用擷取，保留最新畫面。
- `internal/server/screen.go`：唯讀 WebSocket，收到應用訊息會關閉；螢幕設定只接受已驗證的 loopback。
- `internal/server/canvas.go` / `internal/mesh`：`/m/{machine}/...` 轉送到目標 `/local/...`，移除瀏覽器憑證。
- `web/src/nodes/ScreenNode.tsx`：呈現圖片；ComputerNode 提供本機設定。
- 驗證包含本機 token、同一 Tailscale 使用者與已設定的 Cloudflare peer。不能只驗證前端按鈕，目標 daemon 必須自行判斷權限。

```text
ScreenFace
  ├─ 既有 /screen/ws                 ← JPEG，舊版唯讀保留
  ├─ 新增 /screen/stream/ws          ← 與畫面配對的尺寸資訊 + JPEG
  └─ 新增 /screen/control/ws         ↔ 租用控制權、輸入、剪貼簿
          ↓ 本機 daemon → 既有 mesh → 目標 daemon 的相同 /local 路徑
                                     ↓
                              screen.Manager
                       權限、單一控制者、生命週期
                                     ↓
                         Windows 輸入/剪貼簿/擷取
```

控制與畫面使用不同 socket，避免 JPEG 寫入阻塞鍵鼠事件。剪貼簿沿用控制 socket；限制訊息大小，不另設儲存服務。新路徑必須逐一加入 `canvas.go` 轉送映射，不能假設通用轉送會處理。

## 3. 固定協定與相容性

沿用全域 mesh Protocol=2；新增能力是可選欄位，不強迫所有電腦一起升級。screen offer 保留 machine/supported，新增 `remoteDesktop: 1` 代表新協定；沒有此欄位時只連舊的唯讀 socket，不嘗試輸入。graph.ts 必須驗證能力欄位，不能直接信任 arbitrary offer。開啟畫面後，server hello 才是最新權限的依據。

`/screen/stream/ws` 使用 JSON 文字訊息與 JPEG 二進位訊息。第一則為 `{"type":"hello","version":1}`。每一張 JPEG 前緊接一則 `{"type":"frame","width":1920,"height":1080}`，width/height 是擷取當時的實體主螢幕像素，不是縮圖尺寸。單一 writer 保證 metadata 與 JPEG 不交錯。前端只在圖片 decode 完成後一起換上畫面與對應尺寸。未知版本拒絕控制並呈現可理解的錯誤。

控制 socket 第一則 server 訊息：

```json
{"type":"hello","version":1,"controlAllowed":false,"clipboardAllowed":false}
```

下列為 client → server 的固定訊息；所有數字必須有限，未知欄位/型別/按鍵均拒絕。

| type | 欄位與語意 |
| --- | --- |
| acquire | 要求此 socket 成為唯一控制者；需 allowScreenView + allowScreenControl |
| release | 釋放控制權及所有此連線持有的鍵鼠按鍵；可重複呼叫 |
| heartbeat | 控制者每 1 秒送出；超過 5 秒無心跳即撤銷並釋放按鍵 |
| pointer | kind=move/down/up，x/y 為影像內 0..1，button=0/1/2（down/up），width/height 為目前所見實體尺寸 |
| wheel | dx/dy 為 CSS pixel 正規化後的有限值，另帶 x/y/width/height；服務端限制範圍，Windows 累積不足一格的滾動量 |
| key | code=瀏覽器 KeyboardEvent.code 的明確白名單，down=boolean；修飾鍵也各自傳 down/up，不靠猜測字元反推按鍵 |
| text | text=已完成組字的 Unicode 文字；不得與同次 key 事件重複輸入 |
| clipboard-enable | enabled=boolean；必須由使用者在控制工作階段明確啟用，且主機允許 clipboard |
| clipboard-get | 要求目前遠端純文字；僅限已啟用剪貼簿的控制者 |
| clipboard-set | text=純文字、id=本次更新識別；不等同於貼上命令，必須回 ack 後才送 Ctrl+V |

server → client：`control`（state=granted/busy/released）、`clipboard`（text、revision）、`ack`（id）、`error`（code、message）。clipboard-set 成功 ack 必須在 OS 寫入成功後；不記錄剪貼簿內容。server 送過的 revision 不回送；相同內容不重複寫入。首次啟用只建立基準，不自動覆蓋任一端現有剪貼簿。

安全限制：每則 JSON 最多 256 KiB，純文字最多 64 KiB UTF-8、單次 text 最多 8 KiB；不接受 binary control 訊息、NUL、無效 UTF-8 或不合理尺寸。限制輸入事件速率與待處理訊息量，超限斷線並 release；不能為節流丟掉 keyup/buttonup。滑鼠 move 可以合併，按鍵、按下/放開、文字及剪貼簿保持順序。

Native API 由 T1 定義並維持以下名稱（T2/T3 依此串接）：

```go
type Frame struct { JPEG []byte; Width, Height int }
func CaptureFrames(context.Context) <-chan Frame
// 既有 Capture(ctx) <-chan []byte 保留作相容 wrapper。
type Input struct {
    Type string `json:"type"`
    Kind string `json:"kind,omitempty"`
    X float64 `json:"x,omitempty"`
    Y float64 `json:"y,omitempty"`
    DX float64 `json:"dx,omitempty"`
    DY float64 `json:"dy,omitempty"`
    Button int `json:"button,omitempty"`
    Width int `json:"width,omitempty"`
    Height int `json:"height,omitempty"`
    Code string `json:"code,omitempty"`
    Down bool `json:"down,omitempty"`
    Text string `json:"text,omitempty"`
}
func ValidateInput(Input) error
type Desktop struct { /* native resources + per-controller held keys */ }
func NewDesktop() (*Desktop, error)
func (*Desktop) Apply(Input) error
func (*Desktop) Release() error
func (*Desktop) ReadClipboard() (string, error)
func (*Desktop) WriteClipboard(string) error
func (*Desktop) Close() error
```

原生 API 必須回傳錯誤；OS 執行緒/剪貼簿視窗生命週期由 Desktop 負責，不讓 HTTP handler 管理 HWND。非 Windows 同簽名回 ErrUnavailable。T2 以小型 interface 注入 fake 進行測試，不測試時操作使用者桌面。

## 4. 權限、生命週期與原生輸入

保留 screen-settings.json 及 allowScreenView；新增 allowScreenControl、allowClipboard，兩者缺值視為 false。PATCH 為部分更新，不清掉未傳入欄位，落盤成功後才發布狀態。現有唯讀預設與使用者設定不變；新權限不能因升級而開啟。設定端點仍只能由被控端本機 loopback 修改，不能透過 /m 遠端提升權限。

Manager 在授權檢查、取得控制權、撤銷與輸入 dispatch 之間保證一致性；撤銷完成後不能有排隊事件繼續執行。多人可看，但一時間只允許一個 socket 控制，第二個收到 busy，不自動搶占。本機操作保留，第一版不封鎖實體鍵盤滑鼠。allowScreenView=false 關閉所有畫面與控制；control=false 釋放控制者；clipboard=false 立即停止讀寫/監看。

失焦、document hidden、pointercancel、元件卸載、換機器、網路中斷、租用逾時、原生輸入失敗，都需釋放已注入的按鍵與按鈕。release 必須有 server timeout 後援，不能只靠瀏覽器送最後一則訊息。舊 socket 的 cleanup 不得釋放新控制者的按鍵。重連後回唯讀，不能重播輸入與剪貼簿。

Windows 使用 SendInput 與標準 Unicode clipboard API，沿用 golang.org/x/sys/windows，不加入 robotgo/cgo。使用實體像素/DPI awareness；座標對應實際顯示影像，排除 object-fit 留白。尺寸變更時釋放按鍵，拒絕與當前桌面尺寸不符的事件，等待新版畫面。鍵盤白名單需處理左右修飾鍵、extended keys、重複 keydown、輸入失敗與 stuck key。不能自動提升程序權限。

## 5. 前端互動與剪貼簿

ScreenFace 擁有工作階段；小型純函式負責座標與滾輪換算，只有需要跨事件保持的狀態使用 ref。沿用目前元件、樣式及 i18n，不加桌面 UI 框架。工具列提供控制/唯讀、共用剪貼簿、符合視窗/原始大小、全螢幕、手動雙向文字複製。按鈕有可讀標籤、disabled 原因、鍵盤導覽與焦點樣式。

點擊畫面取得控制/焦點，取得 granted 後才送操作，不能默默丟掉第一次點擊或重複注入。pointer capture 維持跨邊界拖曳；pointerup 保證送出，黑邊不點擊。畫面上的滾輪不捲動畫布；工具列與外部區域維持正常行為。視窗外失焦 release，工具列操作也不能留下按鍵。

Ctrl+C/Ctrl+X 在遠端操作；只在已啟用剪貼簿的工作階段監看遠端文字變化。Ctrl+V 優先取得本機文字，送 clipboard-set，收到 ack 後才送貼上組合鍵；使用者未允許讀取時顯示貼上輸入區，不先覆蓋遠端剪貼簿。IME 使用 composition/beforeinput 送完成文字，測中文與 surrogate pair，避免 keydown 與 text 雙重輸入。

瀏覽器 Clipboard API 受 secure context、權限及使用者手勢限制；不能宣稱全面背景同步。預期從本機 loopback 畫布控制遠端；HTTP 遠端頁或權限不允許時，手動複製/貼上區是必要備援。背景頁不持續讀取或覆寫本機剪貼簿。若驗收要求完全等同原生 RustDesk 的背景同步，另立本機 daemon clipboard bridge 工作，明確綁定目標 session 並單獨授權；本次不偷偷擴大瀏覽器以外的剪貼簿存取。

## 6. 畫面效能與 RustDesk 手感驗收

保留「沒有觀看者就停止擷取、慢觀看者只保留最新一張」；不建立無限佇列。新前端不可累積 JPEG decode 工作；同時最多一張正在 decode、一張待取代的最新 frame。擷取與輸入執行分開，控制回應不能等待 JPEG 編碼。

T1 先量測現有 GDI 路徑，減少每張配置/不必要拷貝，加入游標可見性，並量測調整擷取頻率的 CPU/頻寬。以一般桌面操作 1080p、30 fps 為工程目標，不以修改 timer 冒充達標。若 GDI+JPEG 無法達到下列門檻，必須回報證據並在 T4 開始 DXGI + 編碼串流 spike；選擇瀏覽器可解碼方案前不新增依賴或承諾硬體編碼能力。既有 JPEG 保留回退。

固定測試主機、解析度、網路與 RustDesk 畫質設定後比較：點擊、長距離拖曳、捲動、打字、中文組字、複製貼上。LAN 目標 input-to-visible p95 ≤150 ms；移動期間目標 ≥25 fps；CPU、頻寬、記憶體、掉幀數均報實測值。此為待驗證門檻，不是目前效能聲明。WAN 另記 RTT、抖動與 input-to-visible，不拿 LAN 數字保證外網。

游標不得完全消失或產生兩個錯位游標；第一版可把遠端游標畫入 frame 並適當隱藏本機指標，但必須列出其延遲限制。若比較結果不符手感，T4 改獨立游標位置/形狀更新，不把「功能可用」當成整體驗收完成。

## 7. 分工、檔案所有權與合併順序

指定執行器：AGY CLI；指定模型：`gemini-4-argon-high`，不可自行改成 Codex 或其他模型。三個 worker 在同一工作區修改不重疊的檔案，不 commit、不 push、不安裝或啟動修改後的 daemon、不操作真實遠端電腦。測試以 fake 為主；實機輸入/剪貼簿測試另行受控執行，避免動到正在工作的桌面。

| 任務 | 所有檔案/責任 | 依賴與交付 |
| --- | --- | --- |
| T1 Windows 平台 | `internal/screen/native*.go`、`internal/screen/capture*.go` 及對應新測試 | 提供上述 native API、CaptureFrames、游標及擷取效能分析；不得改 screen.go/server/web |
| T2 後端與安全 | `internal/screen/screen.go`、`screen_test.go`、新增 `control*.go`（不可命名 native）、`internal/server`、`internal/mesh/*screen*test.go`、`internal/daemon/daemon.go` | Manager、設定遷移、協定、路由、session、fake tests；依 T1 API 串接，不覆寫 T1 檔案 |
| T3 前端互動 | `web/src/nodes/ScreenNode.tsx`、`ComputerNode.tsx`、新 `screen*.ts` helper/test、`web/src/api.ts`、`graph.ts`、`graph.test.ts`、`i18n.ts`、`styles.css`、`web/tests/e2e/screen.spec.ts` | 依固定 wire contract 用 mock WS 完成操作、剪貼簿、focus、相容性與 UI 測試；不改 backend |
| T4 整合與性能 | 前三項完成後由協調者指派 AGY Argon；此階段才可跨檔案修正 | 整合真實通訊、跨編譯、安全/舊版回歸、實機矩陣與 RustDesk 對照；依測量結果補串流/游標改善 |

T1/T2/T3 可平行。跨界修改先寫入各自 report 的 integration requests，不直接改別人的檔案。介面有衝突以本文件為準，不能各自發明相近協定。T4 必須等待三份報告與程式產物，禁止同時執行會互相覆蓋的全域格式化/建置。報告位置：`docs/handoff/reports/remote-desktop-T{1,2,3,4}.md`。

## 8. 驗收矩陣與完成定義

- 設定舊檔缺欄位仍可載入，新增能力預設關閉；儲存失敗不改記憶體權限。關閉權限即撤銷現有工作階段。
- 未驗證 token、錯誤 Origin、不同 Tailscale 使用者、未授權 Cloudflare peer、偽造轉送 header 都不能操作；新路徑與舊路徑同樣驗證。
- 第二控制者 busy、失焦/斷線/heartbeat timeout 釋放、重連不重播、撤銷與輸入競爭不注入後續事件；釋放失敗有明確錯誤。
- 100/125/150/200% DPI、視窗縮放、黑邊、主螢幕解析度變更、拖曳出畫面後放開；左右 modifier、長按、中文 IME、emoji。
- 剪貼簿雙向、空字串、中文、多行、大小上限、權限拒絕、非 secure context、echo suppression、ack-before-paste、停用後不讀寫；內容不落盤、不寫 log。
- 新舊 daemon/UI 混用保持唯讀；非 Windows 回 supported=false；沒有 viewers 時停止擷取，慢 consumer 不累積 frame。
- 最少執行相關 Go 套件測試、前端 typecheck/Vitest、screen Playwright；整合時再跑 `go test ./...`、可用時 race、`npm run build` 與 Linux 交叉編譯。報告精確區分 PASS、FAIL、未執行，不以 fake test 宣稱實機通過。
- T4 實機與 RustDesk 比較未完成時，整體狀態只能標示「功能實作完成／手感待驗證」，不能標示已達 RustDesk 體驗。

參考：
- https://rustdesk.com/docs/en/self-host/client-configuration/advanced-settings/
- https://github.com/rustdesk/rustdesk/wiki/FAQ
- https://developer.mozilla.org/en-US/docs/Web/API/Clipboard_API
- https://learn.microsoft.com/windows/win32/api/winuser/nf-winuser-sendinput
