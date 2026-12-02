package screen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ShiQu1218/AgentTree/internal/ffmpeg"
	"github.com/ShiQu1218/AgentTree/internal/proc"
)

// VideoOptions are stream bounds, never Windows display-mode changes.
type VideoOptions struct {
	Width  int `json:"width"`
	Height int `json:"height"`
	FPS    int `json:"fps"`
}

func (o VideoOptions) Validate() error {
	if o.Width < 128 || o.Height < 128 || o.Width > 7680 || o.Height > 7680 || o.Width*o.Height > 3840*2160 || o.FPS < 1 || o.FPS > 60 {
		return errors.New("stream bounds must be 128..7680 pixels, at most 3840x2160 pixels total, and 1..60 fps")
	}
	return nil
}
func VideoSize(w, h int, o VideoOptions) (int, int) {
	scale := min(1.0, min(float64(o.Width)/float64(w), float64(o.Height)/float64(h)))
	return max(2, int(float64(w)*scale)/2*2), max(2, int(float64(h)*scale)/2*2)
}

// videoBitrate targets about 0.1 bit per pixel per frame: ~12 Mbps at 1080p60, ~50 Mbps at 4K60.
func videoBitrate(w, h, fps int) int {
	return min(50_000_000, max(2_000_000, w*h*fps/10))
}

// videoArgs builds the ffmpeg command line; output is the ddagrab (DXGI) output index to capture.
func videoArgs(sw, sh, w, h, output int, o VideoOptions, lowLatency bool) []string {
	filter := fmt.Sprintf("setpts=N/(%d*TB)", o.FPS)
	// Native-size frames stay on the GPU. CPU scaling is the compatibility path for smaller streams:
	// scale_d3d11 cannot feed NVENC because NVIDIA rejects its D3D11_BIND_VIDEO_ENCODER output textures.
	if sw != w || sh != h {
		filter = fmt.Sprintf("hwdownload,format=bgra,scale=%d:%d,format=nv12,", w, h) + filter
	}
	// The direct stream encodes only changed frames; the MSE player needs a steady frame rate.
	dup := 1
	if lowLatency {
		dup = 0
	}
	source := fmt.Sprintf("ddagrab=framerate=%d:draw_mouse=0:dup_frames=%d", o.FPS, dup)
	if output > 0 {
		source = fmt.Sprintf("ddagrab=output_idx=%d:framerate=%d:draw_mouse=0:dup_frames=%d", output, o.FPS, dup)
	}
	rate := videoBitrate(w, h, o.FPS)
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-f", "lavfi", "-i", source, "-vf", filter, "-an", "-c:v", "h264_nvenc", "-preset", "p1", "-tune", "ull", "-profile:v", "main", "-level:v", "5.2", "-bf", "0", "-rc-lookahead", "0", "-b:v", strconv.Itoa(rate), "-flush_packets", "1"}
	if lowLatency {
		// FLV frames every packet with its length, so ReadAVC emits a frame without waiting for the next.
		// A VBV of four frames bounds IDR spikes that would otherwise stall the TCP stream.
		return append(args, "-maxrate", strconv.Itoa(rate), "-bufsize", strconv.Itoa(rate/o.FPS*4), "-zerolatency", "1", "-delay", "0", "-g", strconv.Itoa(o.FPS*2), "-fps_mode", "passthrough", "-flvflags", "no_duration_filesize", "-f", "flv", "pipe:1")
	}
	return append(args, "-maxrate", strconv.Itoa(rate*3/2), "-g", strconv.Itoa(o.FPS), "-bufsize", "2M", "-movflags", "+empty_moov+default_base_moof+frag_every_frame", "-f", "mp4", "pipe:1")
}
func ffmpegPath() (string, error) {
	return ffmpeg.Path()
}

type VideoSession struct {
	io.ReadCloser
	Width, Height, SourceWidth, SourceHeight int
	FPS                                      int
	close                                    func()
	failure                                  func() string
}

func (v *VideoSession) Close() error    { v.close(); return nil }
func (v *VideoSession) Failure() string { v.Close(); return v.failure() }

type videoStderr struct{ bytes.Buffer }

func (b *videoStderr) Write(p []byte) (int, error) {
	n := len(p)
	if b.Len() < 64<<10 {
		_, _ = b.Buffer.Write(p[:min(n, (64<<10)-b.Len())])
	}
	return n, nil
}
func videoFailure(message string) string {
	s := strings.ToLower(message)
	switch {
	case strings.Contains(s, "required nvenc api"), strings.Contains(s, "minimum required nvidia driver"), strings.Contains(s, "driver does not support"):
		return "NVIDIA 驅動版本不支援內附編碼器，請更新 NVIDIA 驅動後重試。"
	case strings.Contains(s, "no nvenc capable"), strings.Contains(s, "no capable devices"), strings.Contains(s, "unsupported device"):
		return "無法使用 NVIDIA NVENC。請確認 NVIDIA GPU 與驅動已啟用。"
	case strings.Contains(s, "unknown encoder"), strings.Contains(s, "no such filter"):
		return "FFmpeg 缺少必要的擷取或編碼功能，請重新安裝含 FFmpeg 的 AgentTree。"
	case strings.Contains(s, "duplicateoutput"), strings.Contains(s, "access_denied"), strings.Contains(s, "dxgi_error"), strings.Contains(s, "failed to create duplication"):
		return "無法擷取目前桌面。請確認被控端已有使用者登入，且不是鎖定畫面或不支援的遠端工作階段。"
	default:
		return "GPU 視訊啟動失敗，請確認 NVIDIA 驅動與桌面工作階段，或改用 JPEG。"
	}
}

// StartVideo permits one hardware video session per host, bounding GPU/process use.
// shortcut: NVENC and authenticated TCP transport; add other hardware encoders/WebRTC after measuring this path.
func (m *Manager) StartVideo(ctx context.Context, o VideoOptions, display int) (*VideoSession, error) {
	return m.startVideo(ctx, o, display, false)
}
func (m *Manager) StartAVC(ctx context.Context, o VideoOptions, display int) (*VideoSession, error) {
	return m.startVideo(ctx, o, display, true)
}
func (m *Manager) startVideo(ctx context.Context, o VideoOptions, display int, lowLatency bool) (*VideoSession, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if !m.allowed || !m.supported || m.ctx.Err() != nil {
		m.mu.Unlock()
		return nil, ErrUnavailable
	}
	if m.videoCancel != nil {
		m.mu.Unlock()
		return nil, errors.New("another hardware video session is active")
	}
	ctx, cancel := context.WithCancel(ctx)
	m.videoCancel = cancel
	m.mu.Unlock()
	var once sync.Once
	finish := func() { once.Do(func() { cancel(); m.mu.Lock(); m.videoCancel = nil; m.mu.Unlock() }) }
	sw, sh, output, err := videoDesktopSize(display)
	if err != nil {
		finish()
		return nil, err
	}
	w, h := VideoSize(sw, sh, o)
	m.SetDisplaySize(display, sw, sh)
	path, err := ffmpegPath()
	if err != nil {
		finish()
		return nil, fmt.Errorf("無法載入 FFmpeg。請重新安裝含 FFmpeg 的 AgentTree，或檢查快取資料夾存取權限：%w", err)
	}
	cmd := exec.CommandContext(ctx, path, videoArgs(sw, sh, w, h, output, o, lowLatency)...)
	proc.HideWindow(cmd)
	cmd.WaitDelay = 2 * time.Second
	// Classify a bounded stderr buffer; never expose raw local paths or device details.
	stderr := &videoStderr{}
	cmd.Stderr = stderr
	pipe, done, err := startPiped(cmd)
	if err != nil {
		finish()
		return nil, err
	}
	closeSession := func() { cancel(); pipe.Close(); <-done; finish() }
	var closeOnce sync.Once
	return &VideoSession{ReadCloser: pipe, Width: w, Height: h, SourceWidth: sw, SourceHeight: sh, FPS: o.FPS, close: func() { closeOnce.Do(closeSession) }, failure: func() string { return videoFailure(stderr.String()) }}, nil
}

// startPiped starts cmd with stdout on an os.Pipe owned by the caller. Unlike
// StdoutPipe, cmd.Wait never closes it, so reads cannot race the process exit.
func startPiped(cmd *exec.Cmd) (io.ReadCloser, <-chan struct{}, error) {
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	cmd.Stdout = pw
	err = cmd.Start()
	pw.Close() // the child holds its own copy
	if err != nil {
		pr.Close()
		return nil, nil, err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	return pr, done, nil
}
