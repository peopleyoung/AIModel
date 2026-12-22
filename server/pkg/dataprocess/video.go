package dataprocess

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultMaxExtractFrames  = 2000
	AbsoluteMaxExtractFrames = 10000

	ExtractModeFPS            = "fps"
	ExtractModeIntervalSec    = "interval_sec"
	ExtractModeIntervalFrames = "interval_frames"
	ExtractModeUniformCount   = "uniform_count"
	ExtractModeSceneChange    = "scene_change"
)

var allowedVideoExts = map[string]bool{
	".mp4":  true,
	".mov":  true,
	".avi":  true,
	".mkv":  true,
	".webm": true,
	".m4v":  true,
}

var allowedImageExts = map[string]bool{
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".webp": true,
	".bmp":  true,
}

func IsAllowedVideoPath(name string) bool {
	return allowedVideoExts[strings.ToLower(filepath.Ext(name))]
}

func IsAllowedImagePath(name string) bool {
	return allowedImageExts[strings.ToLower(filepath.Ext(name))]
}

// LocalEntry describes a directory or media file under a configured server local root.
type LocalEntry struct {
	RootIndex    int    `json:"root_index"`
	RelativePath string `json:"relative_path"`
	Name         string `json:"name"`
	IsDir        bool   `json:"is_dir"`
	Kind         string `json:"kind"` // "dir" | "video" | "image"
	SizeBytes    int64  `json:"size_bytes"`
	ModTime      string `json:"mod_time"`
}

// ParseLocalRoots parses a comma-separated DATA_IMPORT_LOCAL_ROOTS env string
// into cleaned, existing absolute directory paths.
func ParseLocalRoots(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" || !filepath.IsAbs(p) {
			continue
		}
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() {
			continue
		}
		if !seen[resolved] {
			seen[resolved] = true
			out = append(out, resolved)
		}
	}
	return out
}

func cleanSafeRelPath(rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "." || rel == "/" {
		return ".", nil
	}
	if strings.ContainsRune(rel, '\x00') || filepath.IsAbs(rel) || strings.HasPrefix(rel, "\\") {
		return "", errors.New("path must be relative inside configured root")
	}
	cleaned := filepath.Clean(rel)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", errors.New("path traversal outside configured root is forbidden")
	}
	return cleaned, nil
}

// ResolveSafeLocalPath validates and resolves (rootIndex, relPath) strictly inside
// allowedRoots using os.OpenRoot + EvalSymlinks to prevent symlink/path traversal.
func ResolveSafeLocalPath(allowedRoots []string, rootIndex int, relPath string) (string, fs.FileInfo, error) {
	if len(allowedRoots) == 0 {
		return "", nil, errors.New("server local import roots are not enabled")
	}
	if rootIndex < 0 || rootIndex >= len(allowedRoots) {
		return "", nil, fmt.Errorf("invalid local root_index %d", rootIndex)
	}
	cleanRel, err := cleanSafeRelPath(relPath)
	if err != nil {
		return "", nil, err
	}
	rootDir := allowedRoots[rootIndex]
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return "", nil, fmt.Errorf("open local root: %w", err)
	}
	defer root.Close()

	info, err := root.Stat(cleanRel)
	if err != nil {
		return "", nil, fmt.Errorf("local path unavailable: %w", err)
	}
	joined := rootDir
	if cleanRel != "." {
		joined = filepath.Join(rootDir, cleanRel)
	}
	resolved, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", nil, fmt.Errorf("resolve local path: %w", err)
	}
	relCheck, err := filepath.Rel(rootDir, resolved)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", nil, errors.New("symlink escapes configured local import root")
	}
	return resolved, info, nil
}

// ListLocalEntries lists directories, videos, and images directly inside (rootIndex, relPath).
func ListLocalEntries(allowedRoots []string, rootIndex int, relPath string) ([]LocalEntry, error) {
	dirPath, info, err := ResolveSafeLocalPath(allowedRoots, rootIndex, relPath)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("requested local path is not a directory")
	}
	dirEntries, err := os.ReadDir(dirPath)
	if err != nil {
		return nil, err
	}
	cleanRel, _ := cleanSafeRelPath(relPath)
	out := make([]LocalEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		entryRel := name
		if cleanRel != "." {
			entryRel = filepath.ToSlash(filepath.Join(cleanRel, name))
		}
		resolved, st, err := ResolveSafeLocalPath(allowedRoots, rootIndex, entryRel)
		if err != nil {
			continue
		}
		_ = resolved
		if st.IsDir() {
			out = append(out, LocalEntry{
				RootIndex:    rootIndex,
				RelativePath: entryRel,
				Name:         name,
				IsDir:        true,
				Kind:         "dir",
				ModTime:      st.ModTime().UTC().Format(time.RFC3339),
			})
			continue
		}
		if !st.Mode().IsRegular() {
			continue
		}
		kind := ""
		if IsAllowedVideoPath(name) {
			kind = "video"
		} else if IsAllowedImagePath(name) {
			kind = "image"
		} else {
			continue
		}
		out = append(out, LocalEntry{
			RootIndex:    rootIndex,
			RelativePath: entryRel,
			Name:         name,
			IsDir:        false,
			Kind:         kind,
			SizeBytes:    st.Size(),
			ModTime:      st.ModTime().UTC().Format(time.RFC3339),
		})
	}
	slices.SortFunc(out, func(a, b LocalEntry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

// ExtractFramesParams configures video frame extraction.
type ExtractFramesParams struct {
	Mode           string  `json:"mode"` // fps | interval_sec | interval_frames | uniform_count | scene_change
	FPS            float64 `json:"fps,omitempty"`
	IntervalSec    float64 `json:"interval_sec,omitempty"`
	IntervalFrames int     `json:"interval_frames,omitempty"`
	UniformCount   int     `json:"uniform_count,omitempty"`
	SceneThreshold float64 `json:"scene_threshold,omitempty"`
	StartSec       float64 `json:"start_sec,omitempty"`
	EndSec         float64 `json:"end_sec,omitempty"`
	OutputFormat   string  `json:"output_format,omitempty"` // jpg | png
	JPEGQuality    int     `json:"jpeg_quality,omitempty"`
	MaxSide        int     `json:"max_side,omitempty"`
	MaxFrames      int     `json:"max_frames,omitempty"`
	DedupAdjacent  bool    `json:"dedup_adjacent,omitempty"`
	AdjacentMaxHam int     `json:"adjacent_max_hamming,omitempty"`
}

func NormalizeExtractFramesParams(in ExtractFramesParams) (ExtractFramesParams, error) {
	p := in
	if p.Mode == "" {
		p.Mode = ExtractModeFPS
	}
	switch p.Mode {
	case ExtractModeFPS:
		if p.FPS <= 0 {
			p.FPS = 1.0
		}
		if p.FPS > 60 {
			return ExtractFramesParams{}, errors.New("fps must be <= 60")
		}
	case ExtractModeIntervalSec:
		if p.IntervalSec <= 0 {
			p.IntervalSec = 1.0
		}
	case ExtractModeIntervalFrames:
		if p.IntervalFrames <= 0 {
			p.IntervalFrames = 30
		}
	case ExtractModeUniformCount:
		if p.UniformCount <= 0 {
			p.UniformCount = 50
		}
		if p.UniformCount > AbsoluteMaxExtractFrames {
			return ExtractFramesParams{}, fmt.Errorf("uniform_count exceeds absolute limit %d", AbsoluteMaxExtractFrames)
		}
	case ExtractModeSceneChange:
		if p.SceneThreshold <= 0 {
			p.SceneThreshold = 0.3
		}
		if p.SceneThreshold < 0.05 || p.SceneThreshold > 0.95 {
			return ExtractFramesParams{}, errors.New("scene_threshold must be between 0.05 and 0.95")
		}
	default:
		return ExtractFramesParams{}, fmt.Errorf("unsupported extraction mode %q", p.Mode)
	}
	if p.StartSec < 0 {
		return ExtractFramesParams{}, errors.New("start_sec must be >= 0")
	}
	if p.EndSec > 0 && p.EndSec <= p.StartSec {
		return ExtractFramesParams{}, errors.New("end_sec must be greater than start_sec")
	}
	p.OutputFormat = strings.ToLower(strings.TrimSpace(p.OutputFormat))
	if p.OutputFormat == "" {
		p.OutputFormat = "jpg"
	}
	if p.OutputFormat != "jpg" && p.OutputFormat != "png" {
		return ExtractFramesParams{}, errors.New("output_format must be jpg or png")
	}
	if p.JPEGQuality <= 0 {
		p.JPEGQuality = DefaultJPEGQuality
	}
	if p.JPEGQuality < 50 || p.JPEGQuality > 100 {
		return ExtractFramesParams{}, errors.New("jpeg_quality must be between 50 and 100")
	}
	if p.MaxFrames <= 0 {
		p.MaxFrames = DefaultMaxExtractFrames
	}
	if p.MaxFrames > AbsoluteMaxExtractFrames {
		return ExtractFramesParams{}, fmt.Errorf("max_frames exceeds absolute limit %d", AbsoluteMaxExtractFrames)
	}
	if p.MaxSide < 0 || p.MaxSide > 8192 {
		return ExtractFramesParams{}, errors.New("max_side must be between 0 and 8192")
	}
	if p.AdjacentMaxHam <= 0 {
		p.AdjacentMaxHam = 4
	}
	return p, nil
}

// VideoProbeResult reports video metadata and estimated extraction volume.
type VideoProbeResult struct {
	DurationSec           float64 `json:"duration_sec"`
	FPS                   float64 `json:"fps"`
	Width                 int     `json:"width"`
	Height                int     `json:"height"`
	Codec                 string  `json:"codec"`
	SizeBytes             int64   `json:"size_bytes"`
	EstimatedTotalFrames  int     `json:"estimated_total_frames"`
	EstimatedOutputFrames int     `json:"estimated_output_frames"`
	EstimatedOutputBytes  int64   `json:"estimated_output_bytes"`
}

func parseFFProbeRate(raw string) float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "0/0" {
		return 0
	}
	if numStr, denStr, ok := strings.Cut(raw, "/"); ok {
		num, err1 := strconv.ParseFloat(numStr, 64)
		den, err2 := strconv.ParseFloat(denStr, 64)
		if err1 == nil && err2 == nil && den > 0 {
			return math.Round((num/den)*1000) / 1000
		}
		return 0
	}
	v, _ := strconv.ParseFloat(raw, 64)
	return math.Round(v*1000) / 1000
}

// EstimateExtractedFrames estimates output frame count for a given probe & params.
func EstimateExtractedFrames(probe VideoProbeResult, p ExtractFramesParams) int {
	dur := probe.DurationSec
	if p.EndSec > 0 && p.EndSec < dur {
		dur = p.EndSec
	}
	if p.StartSec > 0 {
		dur = math.Max(0, dur-p.StartSec)
	}
	if dur <= 0 {
		return 0
	}
	var est int
	switch p.Mode {
	case ExtractModeFPS:
		est = int(math.Ceil(dur * p.FPS))
	case ExtractModeIntervalSec:
		est = int(math.Floor(dur/p.IntervalSec)) + 1
	case ExtractModeIntervalFrames:
		fps := probe.FPS
		if fps <= 0 {
			fps = 25
		}
		total := int(math.Ceil(dur * fps))
		est = max(1, total/p.IntervalFrames)
	case ExtractModeUniformCount:
		est = p.UniformCount
	case ExtractModeSceneChange:
		// This is a volume estimate, not a promise that decoding will succeed.
		// Keep short and low-change clips from appearing to have no output.
		est = max(1, int(math.Ceil(dur/3.0)))
	}
	if est > p.MaxFrames {
		est = p.MaxFrames
	}
	return est
}

// ProbeVideo runs ffprobe safely with argument slices (no shell) and estimates extraction volume.
func ProbeVideo(ctx context.Context, videoPath string, params *ExtractFramesParams) (VideoProbeResult, error) {
	ffprobeBin, err := exec.LookPath("ffprobe")
	if err != nil {
		return VideoProbeResult{}, errors.New("ffprobe is not installed in backend runtime")
	}
	pCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(pCtx, ffprobeBin,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		"-select_streams", "v:0",
		videoPath,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 400 {
			msg = msg[:400]
		}
		return VideoProbeResult{}, fmt.Errorf("ffprobe failed: %v (%s)", err, msg)
	}

	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
			Size     string `json:"size"`
		} `json:"format"`
		Streams []struct {
			CodecName    string `json:"codec_name"`
			Width        int    `json:"width"`
			Height       int    `json:"height"`
			AvgFrameRate string `json:"avg_frame_rate"`
			RFrameRate   string `json:"r_frame_rate"`
			NbFrames     string `json:"nb_frames"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		return VideoProbeResult{}, fmt.Errorf("parse ffprobe json: %w", err)
	}
	if len(parsed.Streams) == 0 {
		return VideoProbeResult{}, errors.New("no video stream found in file")
	}
	st := parsed.Streams[0]
	dur, _ := strconv.ParseFloat(parsed.Format.Duration, 64)
	sz, _ := strconv.ParseInt(parsed.Format.Size, 10, 64)
	fps := parseFFProbeRate(st.AvgFrameRate)
	if fps <= 0 {
		fps = parseFFProbeRate(st.RFrameRate)
	}
	totalFrames, _ := strconv.Atoi(st.NbFrames)
	if totalFrames <= 0 && dur > 0 && fps > 0 {
		totalFrames = int(math.Round(dur * fps))
	}
	res := VideoProbeResult{
		DurationSec:          math.Round(dur*1000) / 1000,
		FPS:                  fps,
		Width:                st.Width,
		Height:               st.Height,
		Codec:                st.CodecName,
		SizeBytes:            sz,
		EstimatedTotalFrames: totalFrames,
	}
	if params != nil {
		if norm, err := NormalizeExtractFramesParams(*params); err == nil {
			res.EstimatedOutputFrames = EstimateExtractedFrames(res, norm)
			perFrame := int64(250 << 10) // ~250 KiB average JPEG estimate
			if norm.OutputFormat == "png" {
				perFrame = int64(1200 << 10)
			}
			res.EstimatedOutputBytes = int64(res.EstimatedOutputFrames) * perFrame
		}
	}
	return res, nil
}

// ExtractedFrame describes one extracted frame file written to outDir.
type ExtractedFrame struct {
	LocalPath string  `json:"-"`
	FileName  string  `json:"file_name"`
	Index     int     `json:"index"`
	TimeSec   float64 `json:"time_sec"`
}

// ExtractVideoFrames runs ffmpeg safely to extract frames into outDir.
func ExtractVideoFrames(ctx context.Context, videoPath, outDir string, probe VideoProbeResult, p ExtractFramesParams) ([]ExtractedFrame, error) {
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, errors.New("ffmpeg is not installed in backend runtime")
	}
	p, err = NormalizeExtractFramesParams(p)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(outDir, 0o750); err != nil {
		return nil, err
	}

	inputArgs := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-threads", "2"}
	if p.StartSec > 0 {
		inputArgs = append(inputArgs, "-ss", fmt.Sprintf("%.3f", p.StartSec))
	}
	inputArgs = append(inputArgs, "-i", videoPath)
	if p.EndSec > 0 && p.EndSec > p.StartSec {
		inputArgs = append(inputArgs, "-t", fmt.Sprintf("%.3f", p.EndSec-p.StartSec))
	}

	var filters []string
	var scaleFilter string
	effectiveFPS := p.FPS
	switch p.Mode {
	case ExtractModeFPS:
		filters = append(filters, fmt.Sprintf("fps=%.6f", p.FPS))
	case ExtractModeIntervalSec:
		effectiveFPS = 1.0 / p.IntervalSec
		filters = append(filters, fmt.Sprintf("fps=%.6f", effectiveFPS))
	case ExtractModeIntervalFrames:
		filters = append(filters, fmt.Sprintf("select=not(mod(n\\,%d))", p.IntervalFrames))
	case ExtractModeUniformCount:
		dur := probe.DurationSec
		if p.EndSec > 0 && p.EndSec < dur {
			dur = p.EndSec
		}
		dur = math.Max(0.1, dur-p.StartSec)
		effectiveFPS = float64(p.UniformCount) / dur
		filters = append(filters, fmt.Sprintf("fps=%.6f", effectiveFPS))
	case ExtractModeSceneChange:
		filters = append(filters, sceneChangeSelectFilter(p.SceneThreshold))
	}
	if p.MaxSide > 0 {
		scaleFilter = fmt.Sprintf("scale=w='if(gt(iw,ih),min(iw,%d),-2)':h='if(gt(iw,ih),-2,min(ih,%d))'", p.MaxSide, p.MaxSide)
		filters = append(filters, scaleFilter)
	}
	args := append([]string(nil), inputArgs...)
	if p.Mode == ExtractModeIntervalFrames || p.Mode == ExtractModeSceneChange {
		args = append(args, "-vsync", "vfr")
	}
	if len(filters) > 0 {
		args = append(args, "-vf", strings.Join(filters, ","))
	}
	outputArgs := []string{}
	ext := ".jpg"
	if p.OutputFormat == "png" {
		ext = ".png"
	} else {
		// Map JPEG quality [50..100] to ffmpeg -q:v [10..2].
		q := int(math.Round(10.0 - (float64(p.JPEGQuality-50)/50.0)*8.0))
		if q < 2 {
			q = 2
		}
		if q > 10 {
			q = 10
		}
		outputArgs = append(outputArgs, "-q:v", strconv.Itoa(q))
	}
	pattern := filepath.Join(outDir, "frame_%06d"+ext)
	outputArgs = append(outputArgs, pattern)
	args = append(args, "-frames:v", strconv.Itoa(p.MaxFrames))
	args = append(args, outputArgs...)

	if err := runFrameExtraction(ctx, ffmpegBin, args); err != nil {
		return nil, err
	}

	names, err := extractedFrameNames(outDir)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 && p.Mode == ExtractModeSceneChange {
		// The select filter includes n=0. Keep a one-frame fallback for unusual
		// demuxer/decoder inputs that still yield no selected frame.
		fallbackArgs := append([]string(nil), inputArgs...)
		if scaleFilter != "" {
			fallbackArgs = append(fallbackArgs, "-vf", scaleFilter)
		}
		fallbackArgs = append(fallbackArgs, "-frames:v", "1")
		fallbackArgs = append(fallbackArgs, outputArgs...)
		if err := runFrameExtraction(ctx, ffmpegBin, fallbackArgs); err != nil {
			return nil, err
		}
		names, err = extractedFrameNames(outDir)
		if err != nil {
			return nil, err
		}
	}

	frames := make([]ExtractedFrame, 0, len(names))
	for i, name := range names {
		tSec := p.StartSec
		if effectiveFPS > 0 {
			tSec = p.StartSec + float64(i)/effectiveFPS
		} else if probe.FPS > 0 && p.Mode == ExtractModeIntervalFrames {
			tSec = p.StartSec + float64(i*p.IntervalFrames)/probe.FPS
		}
		frames = append(frames, ExtractedFrame{
			LocalPath: filepath.Join(outDir, name),
			FileName:  fmt.Sprintf("frame_%06d_t%010.3fs%s", i+1, tSec, ext),
			Index:     i + 1,
			TimeSec:   math.Round(tSec*1000) / 1000,
		})
	}
	return frames, nil
}

func sceneChangeSelectFilter(threshold float64) string {
	return fmt.Sprintf("select=eq(n\\,0)+gt(scene\\,%.3f)", threshold)
}

func runFrameExtraction(ctx context.Context, ffmpegBin string, args []string) error {
	cmd := exec.CommandContext(ctx, ffmpegBin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 500 {
			msg = msg[:500]
		}
		return fmt.Errorf("ffmpeg extraction failed: %v (%s)", err, msg)
	}
	return nil
}

func extractedFrameNames(outDir string) ([]string, error) {
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), "frame_") {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}
