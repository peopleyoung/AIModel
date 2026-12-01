package nuwa

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const maxEmbeddingTerms = 512
const maxEmbeddingScalars = 131072

var errEmbeddingResultInvalid = errors.New("invalid embedding gateway receipt")

// EmbeddingIdentity contains only the operator-approved, nonsecret identity.
type EmbeddingIdentity struct {
	Model     string `json:"model"`
	Revision  string `json:"revision"`
	GatewayID string `json:"gateway_id"`
}

type EmbeddingJob struct {
	ID          string `json:"id"`
	Model       string `json:"model"`
	Revision    string `json:"revision"`
	GatewayID   string `json:"gateway_id"`
	InputDigest string `json:"input_digest"`
	State       string `json:"state"`
}

// EmbeddingRequest is private to the process/gateway boundary, never API output.
type EmbeddingRequest struct {
	EmbeddingJob
	Terms  []string `json:"terms"`
	Cancel bool     `json:"cancel,omitempty"`
}

type EmbeddingVector struct {
	Index     int       `json:"index"`
	Embedding []float64 `json:"embedding"`
}

func (v *EmbeddingVector) UnmarshalJSON(raw []byte) error {
	var input struct {
		Index     *int      `json:"index"`
		Embedding []float64 `json:"embedding"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || input.Index == nil || len(input.Embedding) == 0 {
		return errEmbeddingResultInvalid
	}
	v.Index, v.Embedding = *input.Index, input.Embedding
	return nil
}

type EmbeddingReceipt struct {
	EmbeddingJob
	Data []EmbeddingVector `json:"data,omitempty"`
}

type EmbeddingGatewayConfig struct{ URL, Model, Revision, APIKey string }

// EmbeddingGateway talks to a durable job service, not a synchronous embeddings
// endpoint. DELETE must persist a tombstone even if PUT has not arrived yet.
type EmbeddingGateway struct {
	endpoint, apiKey string
	identity         EmbeddingIdentity
	client           *http.Client
}

func NewEmbeddingGateway(config EmbeddingGatewayConfig) (*EmbeddingGateway, error) {
	u, err := url.Parse(config.URL)
	if err != nil || u == nil || u.Opaque != "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || strings.Contains(u.Path, "//") || strings.Contains(u.Path, "..") {
		return nil, errors.New("invalid ontology embedding gateway URL")
	}
	loopback := u.Hostname() == "localhost"
	if ip := net.ParseIP(u.Hostname()); ip != nil {
		loopback = ip.IsLoopback()
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, errors.New("ontology embedding gateway requires HTTPS or loopback HTTP")
	}
	if !embeddingLabel(config.Model) || !embeddingLabel(config.Revision) || strings.ContainsAny(config.APIKey, "\r\n") {
		return nil, errors.New("invalid ontology embedding model identity or credential")
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	endpoint := u.String()
	digest := sha256.Sum256([]byte(endpoint))
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &EmbeddingGateway{
		endpoint: endpoint, apiKey: config.APIKey,
		identity: EmbeddingIdentity{Model: config.Model, Revision: config.Revision, GatewayID: hex.EncodeToString(digest[:])},
		client: &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("embedding gateway redirects are forbidden")
		}},
	}, nil
}

func (g *EmbeddingGateway) Identity() EmbeddingIdentity { return g.identity }

func embeddingLabel(value string) bool {
	return value != "" && strings.TrimSpace(value) == value && len(value) <= 200 && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

func embeddingDigest(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size && strings.ToLower(value) == value
}

func (job EmbeddingJob) Valid() bool {
	id, err := uuid.Parse(job.ID)
	if err != nil || id.String() != job.ID || !embeddingLabel(job.Model) || !embeddingLabel(job.Revision) || !embeddingDigest(job.GatewayID) || !embeddingDigest(job.InputDigest) {
		return false
	}
	switch job.State {
	case "queued", "running", "succeeded", "failed", "cancelled":
		return true
	default:
		return false
	}
}

func validateEmbeddingRequest(in EmbeddingRequest) error {
	if !in.EmbeddingJob.Valid() || len(in.Terms) == 0 || len(in.Terms) > maxEmbeddingTerms {
		return errors.New("invalid embedding request")
	}
	for _, term := range in.Terms {
		if term == "" || len(term) > 1024 || !utf8.ValidString(term) || strings.ContainsFunc(term, unicode.IsControl) {
			return errors.New("invalid embedding terms")
		}
	}
	var input bytes.Buffer
	encoder := json.NewEncoder(&input)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(in.Terms)
	digest := sha256.Sum256(bytes.TrimSuffix(input.Bytes(), []byte{'\n'}))
	if hex.EncodeToString(digest[:]) != in.InputDigest {
		return errors.New("embedding input digest mismatch")
	}
	return nil
}

func validateEmbeddingReceipt(in EmbeddingRequest, receipt EmbeddingReceipt) error {
	job, got := in.EmbeddingJob, receipt.EmbeddingJob
	if !got.Valid() || job.ID != got.ID || job.Model != got.Model || job.Revision != got.Revision || job.GatewayID != got.GatewayID || job.InputDigest != got.InputDigest {
		return errors.New("embedding receipt identity mismatch")
	}
	if receipt.State != "succeeded" {
		if len(receipt.Data) != 0 {
			return errors.New("unexpected embedding data")
		}
		return nil
	}
	if len(receipt.Data) != len(in.Terms) {
		return errors.New("embedding vector count mismatch")
	}
	seen, dimension := make([]bool, len(in.Terms)), 0
	for _, row := range receipt.Data {
		if row.Index < 0 || row.Index >= len(seen) || seen[row.Index] || len(row.Embedding) == 0 || len(row.Embedding) > 4096 || len(row.Embedding)*len(seen) > maxEmbeddingScalars || (dimension != 0 && dimension != len(row.Embedding)) {
			return errors.New("invalid embedding vector shape")
		}
		seen[row.Index], dimension = true, len(row.Embedding)
		norm := 0.0
		for _, value := range row.Embedding {
			if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > 1e10 {
				return errors.New("invalid embedding vector value")
			}
			norm += value * value
		}
		if norm <= 1e-24 {
			return errors.New("zero embedding vector")
		}
	}
	return nil
}

// Reconcile first locates the original job. Only an authoritative GET 404 may
// submit it; uncertainty never allocates a new identity. Cancel goes straight to
// the idempotent tombstone endpoint, including before the first submission.
func (g *EmbeddingGateway) Reconcile(ctx context.Context, in EmbeddingRequest) (EmbeddingReceipt, error) {
	var out EmbeddingReceipt
	if err := validateEmbeddingRequest(in); err != nil {
		return out, err
	}
	if in.Model != g.identity.Model || in.Revision != g.identity.Revision || in.GatewayID != g.identity.GatewayID {
		return out, errors.New("embedding configuration changed")
	}
	method := http.MethodGet
	if in.Cancel {
		method = http.MethodDelete
	}
	for attempt := 0; attempt < 2; attempt++ {
		var body io.Reader
		if method != http.MethodGet {
			var data []byte
			if method == http.MethodDelete {
				data, _ = json.Marshal(in.EmbeddingJob)
			} else {
				data, _ = json.Marshal(in)
			}
			body = bytes.NewReader(data)
		}
		request, err := http.NewRequestWithContext(ctx, method, g.endpoint+"/jobs/"+in.ID, body)
		if err != nil {
			return out, errors.New("invalid embedding gateway request")
		}
		request.Header.Set("Content-Type", "application/json")
		if g.apiKey != "" {
			request.Header.Set("Authorization", "Bearer "+g.apiKey)
		}
		response, err := g.client.Do(request)
		if err != nil {
			return out, errors.New("embedding gateway state unknown")
		}
		raw, readErr := io.ReadAll(io.LimitReader(response.Body, (6<<20)+1))
		_ = response.Body.Close()
		if method == http.MethodGet && response.StatusCode == http.StatusNotFound {
			method = http.MethodPut
			continue
		}
		if readErr != nil || len(raw) > 6<<20 || response.StatusCode < 200 || response.StatusCode >= 300 {
			return out, errors.New("embedding gateway state unknown")
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&out) != nil || decoder.Decode(new(any)) != io.EOF {
			return EmbeddingReceipt{}, errEmbeddingResultInvalid
		}
		if err := validateEmbeddingReceipt(in, out); err != nil {
			return EmbeddingReceipt{}, errEmbeddingResultInvalid
		}
		return out, nil
	}
	return out, errors.New("embedding gateway state unknown")
}
