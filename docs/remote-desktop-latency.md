# 低延遲直接解碼

舊版將 NVENC 輸出封裝為 fragmented MP4，再由 MSE 播放器排程播放。本機歷史測量約有 100–150ms 播放器緩衝；原本追趕策略到落後 400ms 才跳轉。這些不是完整操作延遲，但會增加看到遠端反應的等待。

新版保留舊路徑，預設新增以下直接解碼路徑：

Desktop Duplication → NVENC H.264 Annex B → 已認證 WebSocket → WebCodecs → Canvas。

- NVENC 使用 `zerolatency=1`、`delay=0`，停用 B frames 與 lookahead，VBV 約一幀，約每 250ms 一個 keyframe。
- 每個完整 access unit 對應一則訊息，附 keyframe 標記及微秒媒體時間；增量解析支援跨讀取邊界的 start codes，上限 8MiB。
- decoder 輸出後直接繪圖，不經影片播放時鐘，也不再等待下一次 requestAnimationFrame。所有 VideoFrame 用完立即關閉。
- decoder 等候佇列超過兩張會重設並等待 keyframe；接收後超過 150ms 的解碼輸出不繪出。寫入逾 200ms 則結束串流，避免無限制排隊。
- 原認證、Origin、螢幕共用權限、一路硬體串流上限與鍵鼠控制協定維持原有檢查。

控制端需要支援 WebCodecs 的 HTTPS 或 localhost 頁面。4K 要求瀏覽器支援 H.264 硬體解碼，未支援時顯示原因，可降到 1080p 或取消「低延遲」使用舊播放器。

## 統計的意義

「繪出 fps」是 Canvas drawImage 呼叫完成數，不是實體螢幕呈現次數；短暫追趕時可能超過目標 fps。「接收→繪出」從瀏覽器收到影格算到繪圖 API 返回，不包含擷取、編碼、網路與實體掃描顯示。「RTT」是同一視訊連線的應用層 ping 往返時間。不能將任何一個數字宣稱為 input-to-visible 延遲。

## 驗證

- Annex B 解析測試：跨單位元組讀取、3/4-byte start codes、key/delta 分組與大小上限。
- 路由驗證：非法格式拒絕、兩種格式的啟動錯誤能傳回瀏覽器，沿用原權限測試。
- 無 GPU E2E 使用合成黑色 H.264：實際解碼繪圖、突發影格後恢復、切回 JPEG 清理 Canvas。
- 本機 Chrome 硬體解碼、真實 3840×2160 桌面、認證 loopback WebSocket：一次 60 秒平均 58.73 繪出 fps，收到 3616 張、輸出與繪圖均 3616 張、decoder 重設 0 次；末次統計的接收→繪出約 0.4ms。該次未達測試要求的 59fps，不能宣稱穩定 4K60 或 0.4ms 操作延遲。
- 完成清理與統計文字修正後，另一次 60 秒平均 56.66 繪出 fps，收到 3597 張、解碼與繪圖 3582 張、重設 1 次，末次局部耗時約 0.4ms；59fps 的效能門檻仍失敗，未調低驗收門檻。擷取/編碼 600 張至 null 的延遲設定比較為 delay=0：10.305 秒、delay=1：10.441 秒、delay=2：10.543 秒，三者皆正常結束，保留零延遲設定。
- 全庫 Go、screen/server bundled race、42 個前端單元測試、77 個一般 E2E 與 Windows/Linux 建置通過；一般套件跳過 opt-in 真實桌面效能測試。
- 新舊路徑的真實 Chrome 短測均通過：4K 啟動、切到 1920×1080/30、切回 JPEG，程序正常清理。舊 MSE 路徑本次穩態統計為 60.0 呈現 fps、200ms 播放器緩衝；新路徑沒有這層播放器緩衝，仍未量測完整輸入到畫面的改善幅度。

這仍是 TCP：網路丟包與壅塞可能拖住後續影格，瀏覽器也無法取消已排進 TCP 的資料。WebRTC/UDP、跨實體主機與外網、遠端 RTX 4090，以及與 RustDesk 同條件的完整輸入到畫面延遲尚未驗證。

重現：先 `npm run build`；被控端 opt-in 測試使用 `go test -tags ffmpeg_bundle ./internal/server -run TestVideoLiveBrowser -count=1 -v`，與前端設定同一 `AGENTTREE_VIDEO_LIVE_READY` 暫存路徑，再執行 `E2E_BROWSER_CHANNEL=chrome`、`AGENTTREE_VIDEO_SUSTAINED=1` 的 `tests/e2e/video.spec.ts`。測試只將目前桌面串流至認證的本機測試瀏覽器，不錄影；ready 檔含暫時 token，不可分享。`AGENTTREE_VIDEO_MSE=1` 可驗證舊播放器路徑。
