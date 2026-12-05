// Package nuwa executes the supported Nuwa release in a server-owned directory.
package nuwa

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/llm"
)

//go:embed bridge.py
var bridge embed.FS

const Version = "0.9.8.4"

const MaxOutput = 8 << 20

type Runtime struct {
	Python string
	Source string
	State  string
}

func FromEnvironment() (Runtime, error) {
	rt := Runtime{
		Python: os.Getenv("MULTICA_NUWA_PYTHON"),
		Source: os.Getenv("MULTICA_NUWA_SOURCE"),
		State:  os.Getenv("MULTICA_NUWA_STATE"),
	}
	for _, path := range []string{rt.Python, rt.Source, rt.State} {
		if !filepath.IsAbs(path) {
			return Runtime{}, errors.New("Nuwa runtime requires absolute Python, source and state paths")
		}
	}
	raw, err := os.ReadFile(filepath.Join(rt.Source, "package.json"))
	var pkg struct {
		Name    string
		Version string
	}
	if err != nil || json.Unmarshal(raw, &pkg) != nil || pkg.Name != "@hdzk/dsh-nuwa" || pkg.Version != Version {
		return Runtime{}, errors.New("Nuwa runtime release is unavailable")
	}
	return rt, nil
}

type Request struct {
	Action    string            `json:"action"`
	Domain    string            `json:"domain"`
	Arguments json.RawMessage   `json:"arguments,omitempty"`
	Files     map[string]string `json:"files,omitempty"`
	Prior     string            `json:"prior,omitempty"`
}

type Embedding struct {
	Client     *llm.Client
	Model      string
	Dimensions int
}

// Run only receives trusted filesystem coordinates. All business arguments
// enter through stdin as JSON. The Python process inherits no API secrets.
func (rt Runtime) Run(ctx context.Context, dir string, request Request, embedding *Embedding) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	program, err := bridge.ReadFile("bridge.py")
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, rt.Python, "-I", "-B", "-c", string(program), rt.Source, dir)
	cmd.Dir = dir
	cmd.Env = []string{"LANG=C.UTF-8", "TMPDIR=" + dir, "OPENBLAS_NUM_THREADS=1", "OMP_NUM_THREADS=1", "MKL_NUM_THREADS=1"}
	if embedding != nil {
		endpoint, token, closeEndpoint, err := startEmbeddingEndpoint(ctx, embedding)
		if err != nil {
			return nil, err
		}
		defer closeEndpoint()
		cmd.Env = append(cmd.Env,
			"NUWA_EMBEDDING_PROVIDER=embedding_api",
			"NUWA_EMBEDDING_ENDPOINT="+endpoint,
			"NUWA_EMBEDDING_API_KEY_ENV=MULTICA_NUWA_EMBED_KEY",
			"MULTICA_NUWA_EMBED_KEY="+token,
			"NUWA_EMBEDDING_MODEL="+embedding.Model,
			"NUWA_EMBEDDING_DIM="+strconv.Itoa(embedding.Dimensions),
		)
	}
	cmd.Stdin = bytes.NewReader(body)
	output := &limitedOutput{}
	cmd.Stdout = output
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("Nuwa process failed: %w", err)
	}
	raw := output.Bytes()
	if output.exceeded || !json.Valid(raw) {
		return nil, errors.New("Nuwa process returned an invalid response")
	}
	return json.RawMessage(raw), nil
}

type limitedOutput struct {
	bytes.Buffer
	exceeded bool
}

func (b *limitedOutput) Write(input []byte) (int, error) {
	if len(input)+b.Len() <= MaxOutput {
		return b.Buffer.Write(input)
	}
	b.exceeded = true
	return len(input), nil
}

func startEmbeddingEndpoint(ctx context.Context, model *Embedding) (string, string, func(), error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", nil, err
	}
	var entropy [32]byte
	rand.Read(entropy[:])
	token := hex.EncodeToString(entropy[:])
	dimension := model.Dimensions
	var mu sync.Mutex
	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			var req struct {
				Model string   `json:"model"`
				Input []string `json:"input"`
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
			if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || req.Model != model.Model {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			vectors, err := model.Client.Embed(r.Context(), req.Input, dimension)
			if err != nil {
				w.WriteHeader(http.StatusBadGateway)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": llm.FailureCode(err)})
				return
			}
			dimension = len(vectors[0])
			model.Dimensions = dimension
			type item struct {
				Index  int       `json:"index"`
				Vector []float64 `json:"embedding"`
			}
			data := make([]item, len(vectors))
			for i, vector := range vectors {
				data[i] = item{Index: i, Vector: vector}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		}),
	}
	go func() { _ = server.Serve(listener) }()
	return "http://" + listener.Addr().String() + "/v1", token, func() {
		_ = server.Close()
		mu.Lock()
		mu.Unlock()
	}, nil
}
