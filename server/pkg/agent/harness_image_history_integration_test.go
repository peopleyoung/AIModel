package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/harness"
)

// Resume repeatedly includes earlier input and tool images. Exercise the real
// adapter and durable offload projection, rather than trimming wire JSON.
func TestHarnessDistributionBoundsImageHistoryOnResume(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("managed fake-model distribution not supplied")
	}
	d, err := harness.DistributionAt(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, api := range []string{"chat_completions", "responses"} {
		t.Run(api, func(t *testing.T) {
			home, cwd := t.TempDir(), t.TempDir()
			calls, largest := 0, 0
			var previous int
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				calls++
				largest = max(largest, len(raw))
				if len(raw) > (4<<20)+(128<<10) {
					t.Errorf("history images still reuploaded: payload=%d", len(raw))
				}
				if calls > 1 && !strings.Contains(string(raw), "history answer") {
					t.Error("text history lost during resume")
				}
				// The final turn introduces no images; the current image set must
				// remain present and earlier omissions must survive reload.
				images := bytes.Count(raw, []byte("data:image/"))
				if images < 6 || calls == 4 && images != previous {
					t.Errorf("current images lost after resume: count=%d previous=%d", images, previous)
				}
				previous = images
				if api == "responses" {
					writeHarnessFakeResponses(w, "history answer")
				} else {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"history answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
				}
			}))
			defer model.Close()
			options := HarnessOptions{Distribution: d, Profile: harness.Profile{Home: home, Gateway: model.URL + "/v1", Model: "fake-model", API: api, ContextTokens: 1_000_000, MaxOutputTokens: 1024, ImageInput: true}, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fake"}}
			resume := ""
			for turn := 0; turn < 4; turn++ {
				options.InputBlocks = nil
				if turn < 3 {
					for n := 0; n < 6; n++ {
						pixels := image.NewNRGBA(image.Rect(0, 0, 384, 384))
						random := rand.New(rand.NewPCG(uint64(turn*6+n), 17))
						for i := 0; i < len(pixels.Pix); i += 4 {
							v := random.Uint32()
							pixels.Pix[i], pixels.Pix[i+1], pixels.Pix[i+2], pixels.Pix[i+3] = byte(v), byte(v>>8), byte(v>>16), 255
						}
						var encoded bytes.Buffer
						if err := png.Encode(&encoded, pixels); err != nil {
							t.Fatal(err)
						}
						options.InputBlocks = append(options.InputBlocks, map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(encoded.Bytes())})
					}
				}
				session, err := NewHarness(options).Execute(context.Background(), "Keep the current images. Answer with text.", ExecOptions{Cwd: cwd, ResumeSessionID: resume, Timeout: 45 * time.Second})
				if err != nil {
					t.Fatal(err)
				}
				for range session.Messages {
				}
				result := <-session.Result
				if result.Status != "completed" || !session.TerminalObserved() {
					t.Fatalf("turn %d: %+v", turn, result)
				}
				if resume != "" && result.SessionID != resume {
					t.Fatal("resume replaced the official session")
				}
				resume = result.SessionID
			}
			if calls != 4 {
				t.Fatalf("offload spent provider calls: %d", calls)
			}
			var originals, offloads int
			if err := filepath.WalkDir(home, func(path string, entry os.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				if filepath.Ext(path) == ".jsonl" {
					raw, err := os.ReadFile(path)
					if err != nil {
						return err
					}
					for _, line := range bytes.Split(raw, []byte{'\n'}) {
						var event struct {
							Type string `json:"type"`
						}
						_ = json.Unmarshal(line, &event)
						if event.Type == "image/offload" {
							offloads++
						}
					}
				}
				if strings.Contains(path, string(filepath.Separator)+"objects"+string(filepath.Separator)) {
					raw, err := os.ReadFile(path)
					if err != nil {
						return err
					}
					if fmt.Sprintf("%x", sha256.Sum256(raw)) != entry.Name() {
						t.Error("original attachment content changed")
					}
					config, _, err := image.DecodeConfig(bytes.NewReader(raw))
					if err != nil || config.Width != 384 || config.Height != 384 {
						t.Errorf("original image resolution changed: %+v %v", config, err)
					}
					originals++
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if originals != 18 {
				t.Fatalf("original image objects lost: %d", originals)
			}
			if offloads == 0 {
				t.Fatal("no durable official image offload; history will grow again")
			}
			t.Logf("provider calls=%d largest request=%d offload events=%d source files=%d", calls, largest, offloads, originals)
		})
	}
}

func TestHarnessDistributionBoundsTimeoutRetries(t *testing.T) {
	root := os.Getenv("MULTICA_TEST_HARNESS_DIR")
	if root == "" {
		t.Skip("managed fake-model distribution not supplied")
	}
	d, err := harness.DistributionAt(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, api := range []string{"chat_completions", "responses"} {
		t.Run(api, func(t *testing.T) {
			calls := 0
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Should-Retry", "false")
				w.WriteHeader(http.StatusRequestTimeout)
				fmt.Fprint(w, `{"error":{"message":"model upload timed out before transmission completed"}}`)
			}))
			defer model.Close()
			options := HarnessOptions{Distribution: d, Profile: harness.Profile{Home: t.TempDir(), Gateway: model.URL + "/v1", Model: "fake-model", API: api, ContextTokens: 32768, MaxOutputTokens: 1024}, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "DSH_MULTICA_MODEL_TOKEN=fake"}}
			session, err := NewHarness(options).Execute(context.Background(), "Answer with text.", ExecOptions{Cwd: t.TempDir(), Timeout: 45 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			result := <-session.Result
			if calls != 2 || result.Status != "failed" || !strings.Contains(result.Error, "TIMEOUT") {
				t.Fatalf("upload timeout repeated unboundedly or mislabeled: calls=%d result=%+v", calls, result)
			}
		})
	}
}
