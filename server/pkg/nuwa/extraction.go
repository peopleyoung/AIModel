package nuwa

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

const ExtractionToolName = "multica_ontology_extraction"
const ExtractionDescription = "Create or query durable ontology extractions from registered material snapshots; claim semantic cards, answer with the exact card revision and input_digest, reason and source evidence; build, cancel or resume the same extraction ID. In an ontology chat, read exact source snapshots with source (material_id, optional offset), wait briefly for processing with wait, and stage a member review using propose with the same fields as answer. Follow each card's expect schema; construction semantic answers wrap native JSON in result. Cards with kind human_review require an authenticated member in the shared UI; task credentials cannot sign them. Source text enters the configured host model when you claim cards; terms may enter the operator-configured durable embedding gateway. Only engine-reported stages are complete. No publication or execution authority. Workspace and task identity come from the host."

var ExtractionParameters = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["submit","get","wait","source","claim","answer","propose","build","cancel","resume"]},"extraction_id":{"type":"string","format":"uuid"},"material_id":{"type":"string","format":"uuid"},"offset":{"type":"integer","minimum":0},"client_token":{"type":"string","format":"uuid"},"sources":{"type":"array","minItems":1,"maxItems":16,"items":{"type":"object","properties":{"material_id":{"type":"string","format":"uuid"},"revision":{"type":"integer","minimum":1}},"required":["material_id","revision"],"additionalProperties":false}},"card_id":{"type":"string"},"revision":{"type":"integer","minimum":1},"input_digest":{"type":"string"},"answer":{"type":"object","additionalProperties":true},"reason":{"type":"string"},"evidence":{"type":"array","items":{"type":"string"}}},"required":["action"],"additionalProperties":false}`)

type ExtractionStage struct {
	Code  string `json:"code"`
	State string `json:"state"`
}
type ExtractionCard struct {
	Kind        string          `json:"kind,omitempty"`
	ID          string          `json:"id"`
	Revision    int             `json:"revision"`
	InputDigest string          `json:"input_digest"`
	Prompt      string          `json:"prompt"`
	Expect      json.RawMessage `json:"expect"`
}
type ExtractionReport struct {
	State            string               `json:"-"`
	EngineVersion    string               `json:"engine_version"`
	Metamodel        string               `json:"metamodel"`
	ErrorCode        string               `json:"error_code"`
	AnsweredCardID   string               `json:"answered_card_id,omitempty"`
	Stages           []ExtractionStage    `json:"stages"`
	Cards            []ExtractionCard     `json:"cards"`
	Artifacts        []ExtractionArtifact `json:"artifacts"`
	Gaps             []string             `json:"gaps"`
	Embedding        *EmbeddingJob        `json:"embedding,omitempty"`
	embeddingRequest *EmbeddingRequest
}
type ExtractionArtifact struct {
	Name    string `json:"name"`
	SHA256  string `json:"sha256"`
	Content string `json:"content"`
}
type ExtractionSource struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Content        string `json:"content"`
	SHA256         string `json:"sha256"`
	MaterialType   string `json:"material_type"`
	CodeNature     string `json:"code_nature"`
	OriginalSource string `json:"original_source"`
	SourceVersion  string `json:"source_version"`
}
type ExtractionRequest struct {
	Action          string             `json:"action"`
	ID              string             `json:"id"`
	WorkspaceID     string             `json:"workspace_id"`
	BuildID         string             `json:"build_id"`
	OperationID     string             `json:"operation_id"`
	InputDigest     string             `json:"input_digest"`
	Sources         []ExtractionSource `json:"sources,omitempty"`
	Answer          json.RawMessage    `json:"answer,omitempty"`
	EmbeddingConfig *EmbeddingIdentity `json:"embedding_config,omitempty"`
	EmbeddingResult *EmbeddingReceipt  `json:"embedding_result,omitempty"`
}
type ExtractionEngine interface {
	Call(context.Context, ExtractionRequest) (ExtractionReport, error)
}

// ExtractionProcess uses only the operator's pinned distribution and private
// state root. It receives no model credentials, task environment or commands.
type ExtractionProcess struct {
	Distribution, Root string
	EmbeddingGateway   *EmbeddingGateway
}

func NewExtractionProcess(distribution, root string) (*ExtractionProcess, error) {
	if !filepath.IsAbs(root) || ValidateDistribution(distribution) != nil {
		return nil, errors.New("invalid managed Nuwa extraction configuration")
	}
	return &ExtractionProcess{Distribution: distribution, Root: root}, nil
}

func (p *ExtractionProcess) Call(ctx context.Context, in ExtractionRequest) (ExtractionReport, error) {
	// Only server configuration and validated gateway receipts cross this seam.
	in.EmbeddingConfig, in.EmbeddingResult = nil, nil
	if p.EmbeddingGateway != nil {
		identity := p.EmbeddingGateway.Identity()
		in.EmbeddingConfig = &identity
	}
	out, err := p.callWorker(ctx, in)
	if err != nil || out.embeddingRequest == nil || out.ErrorCode != "" {
		return out, err
	}
	block := func(code, state string) (ExtractionReport, error) {
		out.State, out.ErrorCode = state, code
		out.Gaps = []string{code, "candidate_build_not_run"}
		return out, nil
	}
	if p.EmbeddingGateway == nil {
		return block("embedding_not_configured", "blocked")
	}
	job, identity := out.embeddingRequest, p.EmbeddingGateway.Identity()
	if job.Model != identity.Model || job.Revision != identity.Revision || job.GatewayID != identity.GatewayID {
		return block("embedding_configuration_changed", "blocked")
	}
	receipt, err := p.EmbeddingGateway.Reconcile(ctx, *job)
	if err != nil {
		if errors.Is(err, errEmbeddingResultInvalid) {
			return block("embedding_result_invalid", "blocked")
		}
		return block("embedding_gateway_state_unknown", "unknown")
	}
	in.EmbeddingResult = &receipt
	return p.callWorker(ctx, in)
}

func (p *ExtractionProcess) callWorker(ctx context.Context, in ExtractionRequest) (ExtractionReport, error) {
	var out ExtractionReport
	for _, id := range []string{in.ID, in.WorkspaceID, in.BuildID, in.OperationID} {
		if _, err := uuid.Parse(id); err != nil {
			return out, errors.New("invalid extraction identity")
		}
	}
	if !filepath.IsAbs(p.Root) || ValidateDistribution(p.Distribution) != nil {
		return out, errors.New("invalid extraction distribution")
	}
	work, err := privateExtractionDirectory(p.Root, in.WorkspaceID, in.ID)
	if err != nil {
		return out, errors.New("invalid extraction workspace")
	}
	// The manifest must cover the durable entry point too.
	raw, err := os.ReadFile(filepath.Join(p.Distribution, "manifest.json"))
	if err != nil {
		return out, err
	}
	var manifest struct {
		Files map[string]string `json:"files"`
	}
	if json.Unmarshal(raw, &manifest) != nil || len(manifest.Files["extraction_worker.py"]) != 64 {
		return out, errors.New("durable extraction component unavailable")
	}
	data, err := json.Marshal(in)
	if err != nil || len(data) > 8<<20 {
		return out, errors.New("extraction request exceeds limit")
	}
	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(callCtx, filepath.Join(p.Distribution, ".venv", "bin", "python"), "-I", "-B", filepath.Join(p.Distribution, "extraction_worker.py"), work)
	cmd.Dir = work
	cmd.Env = []string{"HOME=" + work, "TMPDIR=" + work, "LANG=C.UTF-8"}
	cmd.Stdin = bytes.NewReader(data)
	output := &boundedOutput{remaining: 8 << 20}
	cmd.Stdout = output
	cmd.Stderr = io.Discard
	if err = cmd.Run(); err != nil {
		return out, errors.New("extraction process state unknown")
	}
	var response struct {
		ExtractionReport
		State            string            `json:"state"`
		AnsweredCardID   string            `json:"answered_card_id"`
		ID               string            `json:"id"`
		BuildID          string            `json:"build_id"`
		OperationID      string            `json:"operation_id"`
		InputDigest      string            `json:"input_digest"`
		EmbeddingRequest *EmbeddingRequest `json:"embedding_request"`
	}
	if json.Unmarshal(output.buffer.Bytes(), &response) != nil || response.ID != in.ID || response.BuildID != in.BuildID || response.OperationID != in.OperationID || response.InputDigest != in.InputDigest {
		return out, errors.New("invalid extraction response")
	}
	out = response.ExtractionReport
	out.State = response.State
	out.AnsweredCardID = response.AnsweredCardID
	out.embeddingRequest = response.EmbeddingRequest
	if out.Embedding != nil && !out.Embedding.Valid() {
		return ExtractionReport{}, errors.New("invalid embedding job response")
	}
	if out.embeddingRequest != nil {
		if validateEmbeddingRequest(*out.embeddingRequest) != nil || out.Embedding == nil || out.embeddingRequest.EmbeddingJob != *out.Embedding {
			return ExtractionReport{}, errors.New("invalid embedding request response")
		}
	}
	return out, nil
}

func privateExtractionDirectory(root, workspaceID, extractionID string) (string, error) {
	rootInfo, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		if err = os.MkdirAll(root, 0700); err != nil {
			return "", err
		}
		rootInfo, err = os.Lstat(root)
	}
	if err != nil || rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() || rootInfo.Mode().Perm()&0077 != 0 {
		return "", errors.New("extraction root must be a private directory")
	}
	parent := root
	for _, segment := range []string{workspaceID, extractionID} {
		parent = filepath.Join(parent, segment)
		if err = os.Mkdir(parent, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		info, statErr := os.Lstat(parent)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return "", errors.New("extraction directory must be private")
		}
	}
	return parent, nil
}

func ValidateDistribution(root string) error { return validateDistribution(root) }
