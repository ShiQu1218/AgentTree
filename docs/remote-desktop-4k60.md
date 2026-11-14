# 自訂串流解析度與 FPS／4K60 升級架構

狀態：已完成第一版 GPU 串流、自訂設定與真實本機 60 秒驗證。下方架構是目標與設計脈絡；實際交付範圍及測量見本節，不能把尚未交付的 WebRTC 或其他編碼器當作已完成。

後續已增加 WebCodecs 直接解碼以降低互動等待，見 [低延遲驗證](remote-desktop-latency.md)。本文件 59.51 呈現 fps 的測量屬於舊 MSE 路徑，不能挪用為新路徑的驗收結果。

## 已交付與實測（2026-11-14）

- 新增 `/screen/video/ws`，沿用既有認證、Origin 檢查與 mesh 路由轉送。
- Windows Desktop Duplication → NVENC H.264 → fragmented MP4 / WebSocket → Media Source Extensions 播放，保留 JPEG 回退。沒有新增 Go/npm 相依套件。
- 原始尺寸直接在 GPU 上擷取/編碼；縮小串流時使用相容 CPU 縮放再交給 NVENC。實測本機 FFmpeg 的 scale_d3d11 在建立紋理時失敗，未將該不可用路徑交付。
- 自訂寬/高上限、1–60 FPS；總像素至多 3840×2160，維持比例、不放大、不改 OS 桌面解析度。工具列顯示實際尺寸、呈現 FPS 與播放器緩衝時間。
- 需求：Windows 與相容 NVIDIA NVENC 驅動。新版 Windows 發行版已內附固定靜態 FFmpeg，安裝與更新不再依賴被控端 PATH；未封裝開發版才使用執行檔旁或 PATH 的 FFmpeg。詳見 [封裝與離線驗證](ffmpeg-bundle.md)。
- 目前 GPU 模式限單一啟用螢幕、每台被控電腦一路 GPU 串流；避免 DXGI output 0 與主螢幕不一致導致鍵鼠操作錯誤。多螢幕可使用 JPEG 模式。
- 真實同機 loopback 測試：3840×2160 桌面 → 真實 Go server/WebSocket → Chromium，暖機後連續 60 秒，依 video playback quality 扣除 dropped frames 計算，平均 **59.51 呈現 fps**。單次暖機後統計 60.0–60.1 fps，播放器緩衝約 100–150ms；這不是 input-to-visible 延遲量測。
- 真實擷取+編碼+fMP4 輸出至 null：600 張 4K 桌面畫面，10.073 秒，exit=0。
- 真實連線由 4K60 切到 1920×1080/30 並重新建立編碼/播放成功，停止串流後 FFmpeg 正常結束。
- 全庫 Go、screen/server/mesh race、42 個前端單元測試、76 個既有 E2E、Windows/Linux 建置通過。GPU opt-in E2E 另行通過；一般全套預設跳過該項，避免無預警擷取桌面。
- 尚未驗證：跨實體機器、Tailscale/Cloudflare 外網性能、其他 GPU、不同 DPI/多螢幕與 RustDesk 同條件對照。未宣稱所有網路可維持 4K60。

可重現的 opt-in 真實測試（會將目前桌面串流至本機測試瀏覽器，不存畫面）：先建置前端；同一 ready 路徑分別設定給 `AGENTTREE_VIDEO_LIVE_READY`，啟動 `go test ./internal/server -run TestVideoLiveBrowser -count=1 -v`，再啟動 `npm run test:e2e -- tests/e2e/video.spec.ts`。加上 `AGENTTREE_VIDEO_SUSTAINED=1` 執行 60 秒呈現量測。ready 檔內含暫時測試 token，測試結束自動移除，不應分享。

## 使用者需求與語意

- 在遠端螢幕工具列設定串流尺寸與目標 FPS，提供 1080p、1440p、3840×2160、自訂與來源原始尺寸。
- FPS 提供 15、30、60 與 1–60 的自訂值；4K60 是實際動態畫面驗收目標，不只是下拉選單中的選項。
- 尺寸設定是串流畫質上限：保持來源比例、不放大來源、不更改 Windows 顯示設定。1080p 來源不宣稱提供原生 4K 細節。變更遠端桌面實際解析度屬於不同功能。
- 顯示請求尺寸/FPS、實際編碼尺寸、實際呈現幀率及目前編碼方式。靜止畫面省略重複更新時，不能把更新數當成最大動態 FPS 能力。

## 已知限制與量測事實

- 現有 capture_windows.go 使用 GDI、CPU 轉換及標準庫 JPEG，最長邊 1920、排程上限 30 fps。
- T1 合成 1080p JPEG benchmark 約 26.6ms/frame，只是記憶體轉換與 CPU 編碼，未含實際擷取、網路或呈現；不能據此推定已支援 4K60。
- 本次環境偵測到 NVIDIA GeForce RTX 5080、AMD Radeon Graphics 與已安裝的 FFmpeg；這不代表其他被控電腦具備相同能力，也不代表已測過其編碼器。

### 本機合成編碼驗證

已執行（未擷取桌面、未寫入影片檔）：

```powershell
ffmpeg -hide_banner -nostdin -f lavfi -i testsrc2=size=3840x2160:rate=60 -frames:v 120 -c:v h264_nvenc -preset p1 -tune ull -bf 0 -b:v 40M -f null - -benchmark
```

結果 exit=0，NVENC H.264 成功編碼 3840×2160、60 fps 的 120 張合成畫面，rtime=0.476 秒。這只證明本機短時間合成編碼可行；不包含擷取、網路、解碼、呈現，不是穩定 4K60 串流驗收，也不代表其他被控端支援。FFmpeg build 同時列出 ddagrab、h264_nvenc/amf/qsv，實際僅驗證 NVENC。

## 必要資料路徑

Windows Desktop Duplication／Windows Graphics Capture → GPU 紋理縮放與色彩轉換 → 硬體低延遲 H.264 → 低延遲視訊傳輸 → 瀏覽器硬體解碼與呈現。

第一版優先驗證 H.264，避免直接要求所有控制端支援 AV1/HEVC。硬體編碼不能只依 GPU 名稱判斷，必須檢查編碼器是否可建立、格式/尺寸/FPS 是否支援及實際輸出。無硬體支援時保留既有 JPEG 唯讀/控制回退，明確顯示性能限制，不靜默宣稱 4K60。

GPU capture 與 codec 封裝在 internal/screen 平台檔案；身分驗證、被控端本機權限、鍵鼠及剪貼簿生命週期沿用既有實作。新增可選能力與不同版本的視訊協定，保留舊 /screen/ws 與 JPEG stream，不直接在舊 binary frame 中塞入新編碼格式。

先以本機已安裝 FFmpeg 的合成影像驗證硬體編碼及格式支援，不擷取使用者桌面。正式選用外部程序前須處理發行版封裝、版本/授權、精確引數、程序取消、stderr 不洩漏畫面資料及不同 GPU 的能力探測；未處理之前不把本機 PATH 的 FFmpeg 當作所有使用者都有的依賴。若採原生 Media Foundation 實作，則需覆蓋 COM/MFT 與 GPU 資源生命週期。

WebRTC 作為正式互動視訊優先選項，可處理壅塞與媒體統計；既有 mesh HTTP 路由用於經身分驗證的信令。需要明確驗證 Tailscale/Cloudflare 實際可通的媒體路徑，不能假設 HTTP tunnel 能轉送 UDP。必要時採可通過既有網路的備援傳輸，並顯示實際路徑與延遲限制。不能只在同一條 TCP 上加大視訊佇列。

## 設定與安全界線

- 自訂值只接受整數，拒絕缺值、null、超出硬體/產品限制的尺寸/FPS；設總像素數及位元率上限，避免惡意資源耗用。
- 單一控制者可更改該工作階段串流設定；觀看者不能持續提升全主機擷取資源。多觀看者先共享相同編碼輸出，不預先實作多層編碼。
- 設定變更需回覆實際接受值；重新建立編碼器時先清除舊 decoder 佇列並要求新 keyframe，不能把不同解析度/codec generation 的封包混用。
- 畫面原始尺寸與編碼尺寸分開；滑鼠座標持續依來源實體尺寸換算。
- 低延遲編碼停用會造成重排/長緩衝的模式，限制編碼/傳輸/解碼佇列；壅塞時丟棄可丟棄的視訊更新並要求 keyframe，不丟鍵鼠釋放事件。

## 實作順序與完成定義

1. 合成 3840×2160 動態內容：量測硬體 encoder/decode 能力及 CPU/GPU 使用量；記錄精確設定，不先承諾性能。
2. 整合 GPU 擷取與可取消的編碼工作階段；新增協定能力、設定驗證、重設與回退測試。
3. 工具列串流設定、目標/實際統計、解碼/畫面尺寸 generation、舊端相容與 mock E2E。
4. 在具備 4K 來源的受控 Windows 被控端及控制端做至少 60 秒動態畫面測試：呈現平均至少 59 fps、記錄 p95 frame interval、掉幀、input-to-visible p50/p95、CPU/GPU/記憶體/位元率/RTT。測試條件須與 RustDesk 對照一致。
5. 分別測 LAN 與目標外網連線；未量測外網不保證外網 4K60。設定接受成功、編碼器合成測試或 mock E2E 不能替代端到端性能驗收。

參考：
- https://learn.microsoft.com/en-us/windows/win32/direct3ddxgi/desktop-dup-api
- https://learn.microsoft.com/en-us/windows/win32/medfound/mf-low-latency
- https://learn.microsoft.com/en-us/windows/win32/medfound/h-264-video-encoder
