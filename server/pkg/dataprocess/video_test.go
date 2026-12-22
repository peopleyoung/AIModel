package dataprocess

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSceneChangeSelectFilter(t *testing.T) {
	tests := []struct {
		threshold float64
		want      string
	}{
		{threshold: 0.3, want: `select=eq(n\,0)+gt(scene\,0.300)`},
		{threshold: 0.05, want: `select=eq(n\,0)+gt(scene\,0.050)`},
		{threshold: 0.875, want: `select=eq(n\,0)+gt(scene\,0.875)`},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("threshold_%0.3f", tt.threshold), func(t *testing.T) {
			if got := sceneChangeSelectFilter(tt.threshold); got != tt.want {
				t.Fatalf("sceneChangeSelectFilter(%v) = %q, want %q", tt.threshold, got, tt.want)
			}
		})
	}
}

func TestEstimateSceneChangeFrames(t *testing.T) {
	tests := []struct {
		name   string
		probe  VideoProbeResult
		params ExtractFramesParams
		want   int
	}{
		{
			name:   "short clip is estimated to produce at least one frame",
			probe:  VideoProbeResult{DurationSec: 0.2},
			params: ExtractFramesParams{Mode: ExtractModeSceneChange, MaxFrames: 20},
			want:   1,
		},
		{
			name:   "low change clip is not estimated as empty",
			probe:  VideoProbeResult{DurationSec: 2},
			params: ExtractFramesParams{Mode: ExtractModeSceneChange, SceneThreshold: 0.95, MaxFrames: 20},
			want:   1,
		},
		{
			name:   "estimate is capped by max frames",
			probe:  VideoProbeResult{DurationSec: 30},
			params: ExtractFramesParams{Mode: ExtractModeSceneChange, MaxFrames: 2},
			want:   2,
		},
		{
			name:   "start and end bound the estimate",
			probe:  VideoProbeResult{DurationSec: 20},
			params: ExtractFramesParams{Mode: ExtractModeSceneChange, StartSec: 10, EndSec: 11, MaxFrames: 20},
			want:   1,
		},
		{
			name:   "empty or out of range clip estimates zero",
			probe:  VideoProbeResult{DurationSec: 0},
			params: ExtractFramesParams{Mode: ExtractModeSceneChange, MaxFrames: 20},
			want:   0,
		},
		{
			name:   "start beyond clip estimates zero",
			probe:  VideoProbeResult{DurationSec: 2},
			params: ExtractFramesParams{Mode: ExtractModeSceneChange, StartSec: 3, MaxFrames: 20},
			want:   0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := EstimateExtractedFrames(tt.probe, tt.params)
			if got != tt.want {
				t.Fatalf("EstimateExtractedFrames() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestExtractVideoFramesSceneChangeZeroFrameFallback(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "ffmpeg-calls.log")
	fakeFFmpeg := filepath.Join(binDir, "ffmpeg")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FFMPEG_TEST_LOG"
has_scene_filter=0
for arg do
  case "$arg" in
    *'select=eq(n\,0)+gt(scene\,0.300)'*) has_scene_filter=1 ;;
  esac
done
if [ "$has_scene_filter" -eq 1 ]; then
  exit 0
fi
for arg do output="$arg"; done
: > "$output"
`
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FFMPEG_TEST_LOG", logPath)

	frames, err := ExtractVideoFrames(context.Background(), "source.mkv", filepath.Join(t.TempDir(), "frames"),
		VideoProbeResult{DurationSec: 2, FPS: 10},
		ExtractFramesParams{Mode: ExtractModeSceneChange, SceneThreshold: 0.3, MaxFrames: 10})
	if err != nil {
		t.Fatalf("ExtractVideoFrames() error = %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("ExtractVideoFrames() returned %d frames, want one fallback frame", len(frames))
	}
	if _, err := os.Stat(frames[0].LocalPath); err != nil {
		t.Fatalf("fallback frame does not exist: %v", err)
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSpace(string(log)), "\n")
	if len(calls) != 2 {
		t.Fatalf("ffmpeg called %d times, want scene extraction plus one-frame fallback", len(calls))
	}
	if !strings.Contains(calls[0], `select=eq(n\,0)+gt(scene\,0.300)`) {
		t.Fatalf("first ffmpeg call did not use the first-frame scene filter: %s", calls[0])
	}
	if strings.Contains(calls[1], "select=") || !strings.Contains(calls[1], "-frames:v 1") {
		t.Fatalf("fallback ffmpeg call should extract one frame without select: %s", calls[1])
	}
}

func TestExtractVideoFramesSceneChangeArgs(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "ffmpeg-args.log")
	fakeFFmpeg := filepath.Join(binDir, "ffmpeg")
	script := `#!/bin/sh
printf '%s\n' "$*" > "$FFMPEG_TEST_LOG"
for arg do output="$arg"; done
: > "$output"
`
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FFMPEG_TEST_LOG", logPath)

	frames, err := ExtractVideoFrames(context.Background(), "source.mkv", filepath.Join(t.TempDir(), "frames"),
		VideoProbeResult{DurationSec: 4, FPS: 10},
		ExtractFramesParams{
			Mode: ExtractModeSceneChange, SceneThreshold: 0.55,
			StartSec: 1.25, EndSec: 2.75, MaxFrames: 3,
		})
	if err != nil {
		t.Fatalf("ExtractVideoFrames() error = %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("ExtractVideoFrames() returned %d frames, want one fake output", len(frames))
	}
	args, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"-ss 1.250",
		"-t 1.500",
		`select=eq(n\,0)+gt(scene\,0.550)`,
		"-frames:v 3",
	} {
		if !strings.Contains(string(args), want) {
			t.Errorf("ffmpeg args %q do not contain %q", string(args), want)
		}
	}
}

func TestExtractVideoFramesSceneChangeWithFFmpeg(t *testing.T) {
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	tempDir := t.TempDir()
	staticVideo := filepath.Join(tempDir, "static.mkv")
	cutVideo := filepath.Join(tempDir, "scene-cut.mkv")
	createSyntheticVideo(t, ffmpegBin, staticVideo, false)
	createSyntheticVideo(t, ffmpegBin, cutVideo, true)

	t.Run("static clip keeps its first frame", func(t *testing.T) {
		frames := extractSceneFrames(t, staticVideo, filepath.Join(tempDir, "static-frames"), ExtractFramesParams{
			Mode: ExtractModeSceneChange, SceneThreshold: 0.3, MaxFrames: 10,
		})
		if len(frames) != 1 {
			t.Fatalf("static clip produced %d frames, want only its selected first frame", len(frames))
		}
	})

	t.Run("scene cut keeps first and changed frames", func(t *testing.T) {
		frames := extractSceneFrames(t, cutVideo, filepath.Join(tempDir, "cut-frames"), ExtractFramesParams{
			Mode: ExtractModeSceneChange, SceneThreshold: 0.3, MaxFrames: 10,
		})
		if len(frames) != 2 {
			t.Fatalf("scene-cut clip produced %d frames, want first frame and cut frame", len(frames))
		}
	})

	t.Run("max frames caps scene output", func(t *testing.T) {
		frames := extractSceneFrames(t, cutVideo, filepath.Join(tempDir, "limited-frames"), ExtractFramesParams{
			Mode: ExtractModeSceneChange, SceneThreshold: 0.3, MaxFrames: 1,
		})
		if len(frames) != 1 {
			t.Fatalf("scene-cut clip produced %d frames with max_frames=1", len(frames))
		}
	})

	t.Run("start and end select a valid subinterval", func(t *testing.T) {
		frames := extractSceneFrames(t, cutVideo, filepath.Join(tempDir, "subinterval-frames"), ExtractFramesParams{
			Mode: ExtractModeSceneChange, SceneThreshold: 0.3, StartSec: 1.1, EndSec: 1.9, MaxFrames: 10,
		})
		if len(frames) < 1 {
			t.Fatal("scene-cut clip produced no frames in the requested subinterval")
		}
	})
}

func createSyntheticVideo(t *testing.T, ffmpegBin, outputPath string, withSceneChange bool) {
	t.Helper()
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y"}
	if withSceneChange {
		args = append(args,
			"-f", "lavfi", "-i", "color=c=black:s=64x64:r=10:d=1",
			"-f", "lavfi", "-i", "color=c=white:s=64x64:r=10:d=1",
			"-filter_complex", "[0:v][1:v]concat=n=2:v=1:a=0[v]", "-map", "[v]",
		)
	} else {
		args = append(args, "-f", "lavfi", "-i", "color=c=blue:s=64x64:r=10:d=2")
	}
	args = append(args, "-c:v", "ffv1", outputPath)
	if output, err := exec.Command(ffmpegBin, args...).CombinedOutput(); err != nil {
		t.Fatalf("generate synthetic video: %v: %s", err, strings.TrimSpace(string(output)))
	}
}

func extractSceneFrames(t *testing.T, videoPath, outDir string, params ExtractFramesParams) []ExtractedFrame {
	t.Helper()
	frames, err := ExtractVideoFrames(context.Background(), videoPath, outDir,
		VideoProbeResult{DurationSec: 2, FPS: 10}, params)
	if err != nil {
		t.Fatalf("ExtractVideoFrames() error = %v", err)
	}
	return frames
}
