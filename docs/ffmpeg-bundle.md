# Windows 安裝檔內附 FFmpeg

Windows 發行版以 `ffmpeg_bundle` build tag 將固定的靜態 FFmpeg 放進單一 AgentTree.exe。安裝與自動更新仍沿用原來的單一執行檔與 SHA256SUMS，不需要額外下載附件或修改 PATH。

## 建置

```text
python scripts/prepare-ffmpeg.py
go build -tags ffmpeg_bundle -trimpath -ldflags "-s -w" -o agenttree.exe ./cmd/agenttree
```

準備腳本固定 FFmpeg 9.0.2 Gyan essentials 靜態版本與 archive SHA-256，驗證後只保留 ffmpeg.exe、LICENSE.txt、README.txt、來源與建置資訊 NOTICE.txt，再壓縮成可重現的 payload。不要把 MSYS 的動態 FFmpeg.exe 單獨當作可攜版。

發行工作流程先在 stock Windows runner 驗證內附執行檔能在空 PATH 下啟動、列出 ddagrab 與 h264_nvenc，才建置發行檔。一般 `go build` 保留未封裝的開發模式，CI 不需下載大型 payload 即可檢查其他程式碼。

## 安裝與執行

`internal/ffmpeg` 在使用者快取目錄依 payload 雜湊版本化展開 runtime；安裝時預先準備，未走安裝流程的可攜執行也能在首次使用時離線展開。更換 AgentTree 時 FFmpeg 不會遺失，也不會覆寫正在使用的其他版本。每次載入會比對快取與內附內容，損毀快取會重新寫入。快取與授權/來源資訊保留在 `%LOCALAPPDATA%/AgentTree/ffmpeg/`。

發行物包含上游授權與來源說明；發佈時應保留這些資訊與相應來源取得方式。來源：
- https://www.gyan.dev/ffmpeg/builds/packages/ffmpeg-9.0.2-essentials_build.zip
- SHA-256 `60f467265b1e312373dbcd92200c2618a74850f98d3d078e94296bb3fa2047ba`
- https://ffmpeg.org/releases/ffmpeg-9.0.2.tar.xz

## 驗證（2026-11-14）

- Python 準備腳本測試：PASS，包含 SHA 不符時拒絕產出。
- 含 bundle 的 Go ffmpeg/screen/server/install 測試與 race：PASS。
- 空 PATH、獨立 LOCALAPPDATA：內附 FFmpeg 可啟動，ddagrab/NVENC 功能存在。
- 內附靜態 FFmpeg 的真實 4K 桌面串流：PASS，暖機後瀏覽器呈現統計 60.1 fps，並成功切換至 1080p/30。
- 瀏覽器錯誤回歸：PASS，遠端驅動錯誤文字可顯示，不再一律吞成通用停止訊息。
- 未直接連線或驗證使用者的遠端 RTX 4090；它若仍失敗，需依新版顯示的實際錯誤判斷。多螢幕、鎖定/無桌面工作階段與舊驅動仍可能使擷取或編碼無法啟動。
