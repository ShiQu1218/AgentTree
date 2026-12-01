package screen

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestVideoOptionsAndSourceSize(t *testing.T) {
	for _, o := range []VideoOptions{{3840, 2160, 60}, {2160, 3840, 60}, {1920, 1080, 30}} {
		if err := o.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, o := range []VideoOptions{{0, 2160, 60}, {3840, 2160, 61}, {7680, 4320, 60}, {-1, 128, 1}} {
		if o.Validate() == nil {
			t.Fatalf("accepted %+v", o)
		}
	}
	for _, c := range []struct{ w, h, ow, oh int }{{1920, 1080, 1920, 1080}, {3840, 2160, 3840, 2160}, {7680, 4320, 3840, 2160}, {2560, 1600, 2560, 1600}} {
		w, h := VideoSize(c.w, c.h, VideoOptions{3840, 2160, 60})
		if w != c.ow || h != c.oh {
			t.Fatalf("%+v -> %dx%d", c, w, h)
		}
	}
	args := strings.Join(videoArgs(3840, 2160, 3840, 2160, 0, VideoOptions{3840, 2160, 60}, false), " ")
	for _, s := range []string{"ddagrab=framerate=60:draw_mouse=0", "setpts=N/(60*TB)", "h264_nvenc", "-bf 0", "frag_every_frame"} {
		if !strings.Contains(args, s) {
			t.Fatal(args)
		}
	}
	secondary := strings.Join(videoArgs(1920, 1080, 1920, 1080, 2, VideoOptions{1920, 1080, 30}, false), " ")
	if !strings.Contains(secondary, "ddagrab=output_idx=2:framerate=30") {
		t.Fatal(secondary)
	}
	ctx, cancel := context.WithCancel(context.Background())
	directArgs := strings.Join(videoArgs(3840, 2160, 3840, 2160, 0, VideoOptions{3840, 2160, 60}, true), " ")
	for _, want := range []string{"-zerolatency 1", "-delay 0", "-aud 1", "-g 15", "-f h264"} {
		if !strings.Contains(directArgs, want) {
			t.Fatal(directArgs)
		}
	}
	if strings.Contains(directArgs, "mp4") {
		t.Fatal("direct video still uses player container")
	}
	defer cancel()
	m, err := New(ctx, t.TempDir(), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.StartVideo(ctx, VideoOptions{3840, 2160, 60}, 0); err == nil {
		t.Fatal("unsupported host started video")
	}
}

func TestVideoFailureClassifiesDriverWithoutLeakingStderr(t *testing.T) {
	message := videoFailure("private user path: C:/Users/example; Driver does not support the required nvenc API version")
	if !strings.Contains(message, "驅動") || strings.Contains(message, "Users") {
		t.Fatal(message)
	}
	b := &videoStderr{}
	data := bytes.Repeat([]byte("x"), 128<<10)
	n, err := b.Write(data)
	if err != nil || n != len(data) || b.Len() != 64<<10 {
		t.Fatal("stderr not bounded")
	}
}

func TestVideoHelperWritesAndExits(t *testing.T) {
	if os.Getenv("AGENTTREE_VIDEO_HELPER") != "1" {
		return
	}
	_, _ = os.Stdout.Write(bytes.Repeat([]byte("v"), 1024))
	os.Exit(0)
}

func TestStartPipedDrainsOutputAfterExit(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		cmd := exec.Command(exe, "-test.run=^TestVideoHelperWritesAndExits$")
		cmd.Env = append(os.Environ(), "AGENTTREE_VIDEO_HELPER=1")
		pipe, done, err := startPiped(cmd)
		if err != nil {
			t.Fatal(err)
		}
		<-done // the child exited before anything is read; StdoutPipe would be closed by now
		data, err := io.ReadAll(pipe)
		pipe.Close()
		if err != nil {
			t.Fatalf("read after exit: %v", err)
		}
		if len(data) != 1024 {
			t.Fatalf("read %d bytes", len(data))
		}
	}
}
