package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/crypto/ssh"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

var (
	ErrTrainingOnboardingBusy         = errors.New("training onboarding or token cleanup is still in progress")
	ErrTrainingOnboardingTarget       = errors.New("training onboarding target is not allowed")
	ErrTrainingOnboardingCode         = errors.New("training onboarding code is invalid or expired")
	ErrTrainingOnboardingPreflight    = errors.New("training onboarding preflight failed")
	ErrTrainingOnboardingCancelled    = errors.New("training onboarding cancelled")
	ErrTrainingOnboardingInvalidInput = errors.New("training onboarding input is invalid")
)

type TrainingOnboardingConfig struct {
	PlatformPublicURL string
	WorkerImage       string
	RuntimeImage      string
	ImageBundlesDir   string
	PretrainedDir     string
	AllowedCIDRs      []string
	HeartbeatTimeout  time.Duration
	CleanupTimeout    time.Duration
	HTTPClient        *http.Client
	SSHDialer         TrainingSSHDialer
}

const (
	trainingOnboardingDefaultCleanupTimeout  = 30 * time.Second
	trainingOnboardingCancelRevokeBudget     = 8 * time.Second
	trainingOnboardingRetryRevokeBudget      = 45 * time.Second
	trainingOnboardingCancelJoinMaxWait      = 4 * time.Second
	trainingOnboardingRevokeAttemptTimeout   = 5 * time.Second
	trainingOnboardingRevokeInitialBackoff   = 500 * time.Millisecond
	trainingOnboardingRevokeMaxBackoff       = 5 * time.Second
	trainingOnboardingPendingReconcileBudget = 2 * time.Minute
	trainingOnboardingPendingRevokeRowBudget = 12 * time.Second
)

var trainingOnboardingPendingReconcileInterval = 30 * time.Second

type trainingOnboardingRevokePolicy struct {
	cancelBudget   time.Duration
	retryBudget    time.Duration
	attemptTimeout time.Duration
	initialBackoff time.Duration
	maximumBackoff time.Duration
}

func (s *TrainingService) trainingOnboardingRevokePolicy() trainingOnboardingRevokePolicy {
	policy := s.onboardingRevokePolicy
	if policy.cancelBudget <= 0 {
		policy.cancelBudget = trainingOnboardingCancelRevokeBudget
	}
	if policy.retryBudget <= 0 {
		policy.retryBudget = trainingOnboardingRetryRevokeBudget
	}
	if policy.attemptTimeout <= 0 {
		policy.attemptTimeout = trainingOnboardingRevokeAttemptTimeout
	}
	if policy.initialBackoff <= 0 {
		policy.initialBackoff = trainingOnboardingRevokeInitialBackoff
	}
	if policy.maximumBackoff <= 0 {
		policy.maximumBackoff = trainingOnboardingRevokeMaxBackoff
	}
	return policy
}

type trainingOnboardingRevokeFlight struct {
	done   chan struct{}
	cancel context.CancelFunc
	err    error
}

type TrainingSSHDialer func(context.Context, string, *ssh.ClientConfig) (TrainingSSHClient, error)

type TrainingSSHClient interface {
	NewSession() (TrainingSSHSession, error)
	Close() error
}

type TrainingSSHSession interface {
	StdinPipe() (io.WriteCloser, error)
	CombinedOutput(string) ([]byte, error)
	Start(string) error
	Wait() error
	Close() error
}

type trainingOnboardingRemoteRun struct {
	service      *TrainingService
	client       TrainingSSHClient
	workspaceID  pgtype.UUID
	onboardingID pgtype.UUID
	hostDataDir  string

	mu              sync.Mutex
	closed          bool
	closedDone      chan struct{}
	cleanupRunning  bool
	cleanupFinished bool
	cleanupDone     chan struct{}
	cleanupOK       bool
}

func (r *trainingOnboardingRemoteRun) requestCleanup(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	cleanupContext, cancelCleanup := context.WithTimeout(ctx, r.service.trainingOnboardingCleanupTimeout())
	defer cancelCleanup()

	r.mu.Lock()
	if r.closed || r.cleanupFinished {
		ok := r.cleanupOK
		r.mu.Unlock()
		return ok
	}
	if r.cleanupRunning {
		done := r.cleanupDone
		r.mu.Unlock()
		select {
		case <-done:
			r.mu.Lock()
			ok := r.cleanupOK
			r.mu.Unlock()
			return ok
		case <-cleanupContext.Done():
			return false
		}
	}
	done := make(chan struct{})
	r.cleanupDone = done
	r.cleanupRunning = true
	r.mu.Unlock()

	ok := r.cleanupRemote(cleanupContext)
	r.mu.Lock()
	r.cleanupOK = ok
	r.cleanupFinished = true
	r.cleanupRunning = false
	close(done)
	r.mu.Unlock()
	return ok
}

func (r *trainingOnboardingRemoteRun) cleanupRemote(cleanupContext context.Context) bool {
	cleanupBudget := r.service.trainingOnboardingCleanupTimeout()
	downBudget := cleanupBudget * 4 / 5
	rmBudget := cleanupBudget - downBudget
	composePath := filepath.Join(r.hostDataDir, "deploy", "docker-compose.worker.yml")
	envPath := filepath.Join(r.hostDataDir, "deploy", ".env.worker")
	downContext, cancelDown := context.WithTimeout(cleanupContext, downBudget)
	_, downErr := runTrainingRemote(downContext, r.client, "docker compose -f "+trainingShellQuote(composePath)+" --env-file "+trainingShellQuote(envPath)+" down --remove-orphans")
	cancelDown()
	if downErr != nil {
		slog.Warn("training onboarding remote compose cleanup failed", "workspace_id", r.workspaceID.String(), "onboarding_id", r.onboardingID.String(), "error", RedactTrainingText(downErr.Error()))
	}
	envContext, cancelEnv := context.WithTimeout(cleanupContext, rmBudget)
	_, envErr := runTrainingRemote(envContext, r.client, "rm -f -- "+trainingShellQuote(filepath.Join(r.hostDataDir, "deploy", ".env.worker")))
	cancelEnv()
	if envErr != nil && !errors.Is(envErr, context.Canceled) {
		slog.Warn("training onboarding remote credential file cleanup failed", "workspace_id", r.workspaceID.String(), "onboarding_id", r.onboardingID.String(), "error", RedactTrainingText(envErr.Error()))
	}
	return downErr == nil && envErr == nil
}

func (r *trainingOnboardingRemoteRun) closeAfterFinalStatusCheck(contextCancelled bool, fallbackWorkerID pgtype.UUID) {
	cancelled := contextCancelled
	statusContext, cancelStatus := context.WithTimeout(context.Background(), 5*time.Second)
	latest, err := r.service.Queries.GetTrainingWorkerOnboarding(statusContext, db.GetTrainingWorkerOnboardingParams{WorkspaceID: r.workspaceID, ID: r.onboardingID})
	if err == nil {
		cancelled = cancelled || latest.State == "cancelled"
	}
	cancelStatus()
	if err == nil && r.service.onboardingAfterCleanupStatusRead != nil {
		r.service.onboardingAfterCleanupStatusRead(latest)
	}
	if cancelled {
		workerID := fallbackWorkerID
		if err == nil {
			if latest.WorkerID.Valid {
				workerID = latest.WorkerID
			}
		}
		_ = r.service.joinTrainingOnboardingWorkerRevocation(r.workspaceID, r.onboardingID, workerID)
		cleanupContext, cancelCleanup := context.WithTimeout(context.Background(), r.service.trainingOnboardingCleanupTimeout()+5*time.Second)
		r.requestCleanup(cleanupContext)
		cancelCleanup()
	} else {
		cleanupContext, cancelCleanup := context.WithTimeout(context.Background(), r.service.trainingOnboardingCleanupTimeout()+5*time.Second)
		r.waitForCleanup(cleanupContext)
		cancelCleanup()
	}

	r.mu.Lock()
	r.closed = true
	if r.closedDone == nil {
		r.closedDone = make(chan struct{})
	}
	closedDone := r.closedDone
	r.mu.Unlock()

	r.service.onboardingMu.Lock()
	if r.service.onboardingRemoteRuns[r.onboardingID.String()] == r {
		delete(r.service.onboardingRemoteRuns, r.onboardingID.String())
	}
	r.service.onboardingMu.Unlock()

	clientClosed := make(chan struct{})
	go func() {
		_ = r.client.Close()
		close(clientClosed)
	}()
	closeContext, cancelClose := context.WithTimeout(context.Background(), r.service.trainingOnboardingCleanupTimeout()+5*time.Second)
	select {
	case <-clientClosed:
	case <-closeContext.Done():
	}
	cancelClose()
	close(closedDone)
}

func (r *trainingOnboardingRemoteRun) waitForCleanup(ctx context.Context) bool {
	for {
		r.mu.Lock()
		if !r.cleanupRunning {
			ok := r.cleanupOK
			r.mu.Unlock()
			return ok
		}
		done := r.cleanupDone
		r.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return false
		}
	}
}

type defaultTrainingSSHClient struct{ client *ssh.Client }

func (c defaultTrainingSSHClient) NewSession() (TrainingSSHSession, error) {
	return c.client.NewSession()
}

func (c defaultTrainingSSHClient) Close() error { return c.client.Close() }

type TrainingOnboardingRequest struct {
	Mode                       string            `json:"mode"`
	TargetHost                 string            `json:"target_host"`
	TargetPort                 int32             `json:"target_port"`
	NodeName                   string            `json:"node_name"`
	Labels                     map[string]string `json:"labels"`
	MaxParallelJobs            int32             `json:"max_parallel_jobs"`
	HostDataDir                string            `json:"host_data_dir"`
	SSHUser                    string            `json:"ssh_user"`
	SSHPassword                string            `json:"ssh_password,omitempty"`
	SSHPrivateKey              string            `json:"ssh_private_key,omitempty"`
	SSHPrivateKeyPassphrase    string            `json:"ssh_private_key_passphrase,omitempty"`
	ExpectedHostKeyFingerprint string            `json:"expected_host_key_fingerprint,omitempty"`
	TrustOnFirstUse            bool              `json:"trust_on_first_use,omitempty"`
}

type TrainingOnboardingStep struct {
	Name       string         `json:"name"`
	State      string         `json:"state"`
	StartedAt  string         `json:"started_at,omitempty"`
	FinishedAt string         `json:"finished_at,omitempty"`
	ErrorCode  string         `json:"error_code,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

type TrainingWorkerBootstrapRegistration struct {
	Hostname string           `json:"hostname"`
	Hardware TrainingHardware `json:"hardware"`
}

type TrainingWorkerBootstrapResponse struct {
	WorkerID                   pgtype.UUID       `json:"worker_id"`
	Generation                 int32             `json:"generation"`
	Token                      string            `json:"token"`
	PlatformBaseURL            string            `json:"platform_base_url"`
	WorkerImage                string            `json:"worker_image"`
	RuntimeImage               string            `json:"runtime_image"`
	OfflineBundlesAvailable    bool              `json:"offline_bundles_available"`
	PretrainedWeightsAvailable bool              `json:"pretrained_weights_available"`
	HostDataDir                string            `json:"host_data_dir"`
	NodeName                   string            `json:"node_name"`
	Labels                     map[string]string `json:"labels"`
	MaxParallelJobs            int32             `json:"max_parallel_jobs"`
}

type TrainingImageBundle struct {
	Name     string `json:"name"`
	Filename string `json:"filename"`
	Image    string `json:"image"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
}

type TrainingImageManifest struct {
	Bundles []TrainingImageBundle `json:"bundles"`
	Images  []TrainingImageBundle `json:"images"`
}

func (s *TrainingService) trainingOnboardingConfig() TrainingOnboardingConfig {
	c := s.Onboarding
	if c.PlatformPublicURL == "" {
		c.PlatformPublicURL = "http://127.0.0.1:23000"
	}
	if c.WorkerImage == "" {
		c.WorkerImage = "multica/training-worker:latest"
	}
	if c.RuntimeImage == "" {
		c.RuntimeImage = "multica/yolo-training:latest"
	}
	if c.HeartbeatTimeout <= 0 {
		c.HeartbeatTimeout = 90 * time.Second
	}
	if c.HTTPClient == nil {
		c.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	if c.SSHDialer == nil {
		c.SSHDialer = defaultTrainingSSHDialer
	}
	return c
}

func defaultTrainingSSHDialer(ctx context.Context, address string, config *ssh.ClientConfig) (TrainingSSHClient, error) {
	dialer := net.Dialer{Timeout: 15 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	clientConn, channels, requests, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return defaultTrainingSSHClient{client: ssh.NewClient(clientConn, channels, requests)}, nil
}

func ValidateTrainingOnboardingTarget(host string, port int32, allowed []string) error {
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if host == "" {
		return ErrTrainingOnboardingTarget
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsValid() || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return ErrTrainingOnboardingTarget
	}
	if port < 1 || port > 65535 {
		return ErrTrainingOnboardingTarget
	}
	prefixes := allowed
	if len(prefixes) == 0 {
		prefixes = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}
	}
	for _, raw := range prefixes {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err == nil && prefix.Contains(ip) {
			return nil
		}
	}
	return ErrTrainingOnboardingTarget
}

func NewTrainingOnboardingAllowedCIDRs(raw string) []string {
	items := make([]string, 0)
	for _, item := range strings.Split(raw, ",") {
		if item = strings.TrimSpace(item); item != "" {
			if _, err := netip.ParsePrefix(item); err == nil {
				items = append(items, item)
			}
		}
	}
	return items
}

func trainingOnboardingHash(code string) string {
	hash := sha256.Sum256([]byte(code))
	return hex.EncodeToString(hash[:])
}

func trainingBootstrapCode() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func validTrainingOnboardingInput(in TrainingOnboardingRequest) bool {
	if in.Mode != "ssh" && in.Mode != "command" {
		return false
	}
	if in.Mode == "ssh" && (strings.TrimSpace(in.SSHUser) == "" || (in.SSHPassword == "" && in.SSHPrivateKey == "")) {
		return false
	}
	if len(in.NodeName) > 120 || len(in.HostDataDir) > 512 || !safeTrainingHostDataDir(in.HostDataDir) || strings.ContainsAny(in.NodeName, "\r\n\x00=") {
		return false
	}
	if in.TargetPort == 0 {
		in.TargetPort = 22
	}
	if in.MaxParallelJobs < 0 || in.MaxParallelJobs > 16 {
		return false
	}
	if len(in.Labels) > 32 {
		return false
	}
	for key, value := range in.Labels {
		if key == "" || len(key) > 120 || len(value) > 256 || strings.ContainsAny(key+value, "\r\n\x00,=") {
			return false
		}
	}
	return true
}

func safeTrainingHostDataDir(value string) bool {
	if value == "" {
		return true
	}
	if !filepath.IsAbs(value) || strings.ContainsAny(value, "\r\n\x00") {
		return false
	}
	for _, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || strings.ContainsRune("/_-.", char) {
			continue
		}
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

func (s *TrainingService) CreateTrainingWorkerOnboarding(ctx context.Context, ws, actor pgtype.UUID, in TrainingOnboardingRequest) (db.TrainingWorkerOnboarding, string, error) {
	if !validTrainingOnboardingInput(in) {
		return db.TrainingWorkerOnboarding{}, "", ErrTrainingOnboardingInvalidInput
	}
	port := in.TargetPort
	if port == 0 {
		port = 22
	}
	if in.Mode == "ssh" {
		if err := ValidateTrainingOnboardingTarget(in.TargetHost, port, s.trainingOnboardingConfig().AllowedCIDRs); err != nil {
			return db.TrainingWorkerOnboarding{}, "", err
		}
	}
	hostDataDir := in.HostDataDir
	if hostDataDir == "" {
		hostDataDir = "/srv/aimodel/training"
	}
	maxJobs := in.MaxParallelJobs
	if maxJobs == 0 {
		maxJobs = 1
	}
	if in.Labels == nil {
		in.Labels = map[string]string{}
	}
	labels, _ := json.Marshal(in.Labels)
	if len(labels) == 0 {
		labels = []byte(`{}`)
	}
	code := ""
	var codeHash pgtype.Text
	var expires pgtype.Timestamptz
	if in.Mode == "command" {
		var err error
		code, err = trainingBootstrapCode()
		if err != nil {
			return db.TrainingWorkerOnboarding{}, "", err
		}
		codeHash = pgtype.Text{String: trainingOnboardingHash(code), Valid: true}
		expires = trainingTime(s.now().Add(15 * time.Minute))
	}
	row, err := db.TrainingWorkerOnboarding{}, error(nil)
	steps := []byte(`[]`)
	detected := []byte(`{}`)
	err = s.transaction(ctx, ws, func(q *db.Queries) error {
		row, err = q.CreateTrainingWorkerOnboarding(ctx, db.CreateTrainingWorkerOnboardingParams{
			ID: dbid.NewV7(), WorkspaceID: ws, CreatedBy: actor, Mode: in.Mode, State: "pending",
			TargetHost: RedactTrainingText(strings.TrimSpace(in.TargetHost)), TargetPort: port,
			NodeName: RedactTrainingText(strings.TrimSpace(in.NodeName)), Labels: labels,
			MaxParallelJobs: maxJobs, HostDataDir: hostDataDir, CurrentStep: "", Steps: steps,
			BootstrapCodeHash: codeHash, BootstrapCodeExpiresAt: expires,
			DetectedHardware: detected, ErrorCode: "", ErrorMessage: "", ContainerLogsTail: "",
		})
		return err
	})
	if err != nil {
		return db.TrainingWorkerOnboarding{}, "", err
	}
	if in.Mode == "ssh" {
		s.startTrainingWorkerOnboarding(row, in)
	}
	return row, code, nil
}

func (s *TrainingService) startTrainingWorkerOnboarding(row db.TrainingWorkerOnboarding, in TrainingOnboardingRequest) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.onboardingMu.Lock()
	if s.onboardingStops == nil {
		s.onboardingStops = make(map[string]context.CancelFunc)
	}
	if s.onboardingDone == nil {
		s.onboardingDone = make(map[string]chan struct{})
	}
	s.onboardingStops[row.ID.String()] = cancel
	s.onboardingDone[row.ID.String()] = done
	s.onboardingMu.Unlock()
	go func() {
		defer func() {
			if current, getErr := s.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: row.WorkspaceID, ID: row.ID}); getErr == nil {
				row = current
			}
			if recovered := recover(); recovered != nil {
				panicMessage := RedactTrainingText(fmt.Sprintf("training onboarding panic: %v", recovered))
				if ctx.Err() != nil {
					slog.Warn("training onboarding stopped after cancellation panic", "onboarding_id", row.ID.String(), "error", panicMessage)
				} else {
					_ = s.failTrainingWorkerOnboarding(context.Background(), row, "onboarding_panic", panicMessage)
				}
			}
			close(done)
			s.onboardingMu.Lock()
			delete(s.onboardingStops, row.ID.String())
			delete(s.onboardingDone, row.ID.String())
			s.onboardingMu.Unlock()
		}()
		password := []byte(in.SSHPassword)
		privateKey := []byte(in.SSHPrivateKey)
		passphrase := []byte(in.SSHPrivateKeyPassphrase)
		defer clearTrainingBytes(password)
		defer clearTrainingBytes(privateKey)
		defer clearTrainingBytes(passphrase)
		in.SSHPassword, in.SSHPrivateKey, in.SSHPrivateKeyPassphrase = "", "", ""
		if err := s.runTrainingWorkerOnboarding(ctx, row, in, password, privateKey, passphrase); err != nil && ctx.Err() == nil && !errors.Is(err, context.Canceled) {
			if current, getErr := s.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: row.WorkspaceID, ID: row.ID}); getErr == nil {
				row = current
			}
			_ = s.failTrainingWorkerOnboarding(context.Background(), row, onboardingErrorCode(err), err.Error())
		}
	}()
}

func clearTrainingBytes(value []byte) {
	for index := range value {
		value[index] = 0
	}
	trainingOnboardingClearObserverMu.RLock()
	observer := trainingOnboardingClearObserver
	trainingOnboardingClearObserverMu.RUnlock()
	if observer != nil {
		observer(value)
	}
}

// The observer is only used by same-package security tests. It receives the
// already-cleared slice and is never set by production callers.
var (
	trainingOnboardingClearObserverMu sync.RWMutex
	trainingOnboardingClearObserver   func([]byte)
)

type trainingOnboardingError struct {
	code string
	err  error
}

func (e *trainingOnboardingError) Error() string { return e.err.Error() }
func (e *trainingOnboardingError) Unwrap() error { return e.err }

func onboardingError(code string, err error) error {
	return &trainingOnboardingError{code: code, err: err}
}

func onboardingErrorCode(err error) string {
	var typed *trainingOnboardingError
	if errors.As(err, &typed) && typed.code != "" {
		return typed.code
	}
	if errors.Is(err, ErrTrainingOnboardingTarget) {
		return "target_not_allowed"
	}
	if errors.Is(err, ErrTrainingOnboardingPreflight) {
		return "preflight_failed"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	return "onboarding_failed"
}

func (s *TrainingService) saveTrainingWorkerOnboarding(ctx context.Context, row db.TrainingWorkerOnboarding) (db.TrainingWorkerOnboarding, error) {
	return saveTrainingWorkerOnboardingWithQueries(ctx, s.Queries, row)
}

func saveTrainingWorkerOnboardingWithQueries(ctx context.Context, q *db.Queries, row db.TrainingWorkerOnboarding) (db.TrainingWorkerOnboarding, error) {
	return q.SaveTrainingWorkerOnboardingActive(ctx, db.SaveTrainingWorkerOnboardingActiveParams{
		WorkerID: row.WorkerID, State: row.State, TargetHost: row.TargetHost, TargetPort: row.TargetPort,
		NodeName: row.NodeName, Labels: row.Labels, MaxParallelJobs: row.MaxParallelJobs, HostDataDir: row.HostDataDir,
		CurrentStep: row.CurrentStep, Steps: row.Steps, BootstrapCodeHash: row.BootstrapCodeHash,
		BootstrapCodeExpiresAt: row.BootstrapCodeExpiresAt, BootstrapCodeUsedAt: row.BootstrapCodeUsedAt,
		DetectedHardware: row.DetectedHardware, ErrorCode: row.ErrorCode, ErrorMessage: row.ErrorMessage,
		ContainerLogsTail: row.ContainerLogsTail, FinishedAt: row.FinishedAt, WorkspaceID: row.WorkspaceID, ID: row.ID,
	})
}

func (s *TrainingService) registerTrainingOnboardingWorker(ctx context.Context, ws, onboardingID pgtype.UUID, registration TrainingWorkerRegistration) (TrainingWorkerCredential, db.TrainingWorkerOnboarding, error) {
	token, err := trainingToken()
	if err != nil {
		return TrainingWorkerCredential{}, db.TrainingWorkerOnboarding{}, err
	}
	var credential TrainingWorkerCredential
	var updated db.TrainingWorkerOnboarding
	err = s.transaction(ctx, ws, func(q *db.Queries) error {
		current, err := q.LockTrainingWorkerOnboarding(ctx, db.LockTrainingWorkerOnboardingParams{WorkspaceID: ws, ID: onboardingID})
		if err != nil {
			return err
		}
		if current.State != "pending" && current.State != "running" {
			if current.State == "cancelled" {
				return ErrTrainingOnboardingCancelled
			}
			return ErrTrainingConflict
		}
		credential, err = s.registerWorkerWithQueries(ctx, q, ws, registration, token)
		if err != nil {
			return err
		}
		current.WorkerID = credential.Worker.ID
		updated, err = saveTrainingWorkerOnboardingWithQueries(ctx, q, current)
		return err
	})
	if err != nil {
		return TrainingWorkerCredential{}, db.TrainingWorkerOnboarding{}, err
	}
	credential.Worker.TokenHash = ""
	credential.Worker.TokenPrefix = ""
	credential.Token = token
	return credential, updated, nil
}

func (s *TrainingService) updateOnboardingStep(ctx context.Context, row *db.TrainingWorkerOnboarding, name string, state string, metadata map[string]any, stepErr error) error {
	var steps []TrainingOnboardingStep
	if json.Unmarshal(row.Steps, &steps) != nil {
		steps = []TrainingOnboardingStep{}
	}
	now := s.now().Format(time.RFC3339Nano)
	var current *TrainingOnboardingStep
	for index := range steps {
		if steps[index].Name == name && steps[index].FinishedAt == "" {
			current = &steps[index]
			break
		}
	}
	if current == nil {
		steps = append(steps, TrainingOnboardingStep{Name: name, State: state, StartedAt: now, Metadata: metadata})
		current = &steps[len(steps)-1]
	}
	current.State = state
	if metadata != nil {
		current.Metadata = metadata
	}
	if stepErr != nil {
		current.ErrorCode = onboardingErrorCode(stepErr)
	}
	if state == "succeeded" || state == "failed" || state == "cancelled" {
		current.FinishedAt = now
	}
	row.CurrentStep = name
	row.Steps, _ = json.Marshal(steps)
	if state == "failed" {
		row.State = "failed"
	} else if state == "cancelled" {
		row.State = "cancelled"
	}
	_, err := s.saveTrainingWorkerOnboarding(ctx, *row)
	return err
}

func (s *TrainingService) failTrainingWorkerOnboarding(ctx context.Context, row db.TrainingWorkerOnboarding, code, message string) error {
	row.State = "failed"
	row.ErrorCode = RedactTrainingText(code)
	row.ErrorMessage = RedactTrainingText(message)
	row.FinishedAt = trainingTime(s.now())
	row.ContainerLogsTail = RedactTrainingText(row.ContainerLogsTail)
	if row.CurrentStep != "" {
		var steps []TrainingOnboardingStep
		if json.Unmarshal(row.Steps, &steps) != nil {
			steps = []TrainingOnboardingStep{}
		}
		now := s.now().Format(time.RFC3339Nano)
		found := false
		for index := range steps {
			if steps[index].Name == row.CurrentStep && steps[index].FinishedAt == "" {
				steps[index].State = "failed"
				steps[index].FinishedAt = now
				steps[index].ErrorCode = row.ErrorCode
				found = true
				break
			}
		}
		if !found {
			steps = append(steps, TrainingOnboardingStep{Name: row.CurrentStep, State: "failed", StartedAt: now, FinishedAt: now, ErrorCode: row.ErrorCode})
		}
		row.Steps, _ = json.Marshal(steps)
	}
	return func() error {
		_, err := s.saveTrainingWorkerOnboarding(ctx, row)
		return err
	}()
}

func trainingOnboardingDeletable(row db.TrainingWorkerOnboarding) bool {
	switch row.State {
	case "succeeded", "failed":
		return true
	case "cancelled":
		return row.ErrorMessage != "token_revoke_pending"
	default:
		return false
	}
}

func (s *TrainingService) DeleteTrainingWorkerOnboarding(ctx context.Context, ws, id pgtype.UUID) error {
	return s.transaction(ctx, ws, func(q *db.Queries) error {
		row, err := q.LockTrainingWorkerOnboarding(ctx, db.LockTrainingWorkerOnboardingParams{WorkspaceID: ws, ID: id})
		if err != nil {
			return err
		}
		if !trainingOnboardingDeletable(row) {
			return ErrTrainingOnboardingBusy
		}
		return q.DeleteTrainingWorkerOnboarding(ctx, db.DeleteTrainingWorkerOnboardingParams{WorkspaceID: ws, ID: id})
	})
}

func (s *TrainingService) CancelTrainingWorkerOnboarding(ctx context.Context, ws, id pgtype.UUID) (db.TrainingWorkerOnboarding, error) {
	var row db.TrainingWorkerOnboarding
	err := s.transaction(ctx, ws, func(q *db.Queries) error {
		var err error
		row, err = q.LockTrainingWorkerOnboarding(ctx, db.LockTrainingWorkerOnboardingParams{WorkspaceID: ws, ID: id})
		if err != nil {
			return err
		}
		if row.State == "succeeded" || row.State == "failed" || row.State == "cancelled" {
			return nil
		}
		row.State = "cancelled"
		row.ErrorCode = "cancelled"
		row.ErrorMessage = ""
		if row.WorkerID.Valid {
			row.ErrorMessage = "token_revoke_pending"
		}
		row.FinishedAt = trainingTime(s.now())
		var steps []TrainingOnboardingStep
		if json.Unmarshal(row.Steps, &steps) != nil {
			steps = []TrainingOnboardingStep{}
		}
		stepFinishedAt := s.now().Format(time.RFC3339Nano)
		for index := range steps {
			if steps[index].FinishedAt == "" || steps[index].State == "running" || steps[index].State == "pending" {
				steps[index].State = "cancelled"
				steps[index].FinishedAt = stepFinishedAt
			}
		}
		row.Steps, _ = json.Marshal(steps)
		_, err = q.SaveTrainingWorkerOnboarding(ctx, db.SaveTrainingWorkerOnboardingParams{
			WorkerID: row.WorkerID, State: row.State, TargetHost: row.TargetHost, TargetPort: row.TargetPort,
			NodeName: row.NodeName, Labels: row.Labels, MaxParallelJobs: row.MaxParallelJobs, HostDataDir: row.HostDataDir,
			CurrentStep: row.CurrentStep, Steps: row.Steps, BootstrapCodeHash: pgtype.Text{},
			BootstrapCodeExpiresAt: row.BootstrapCodeExpiresAt, BootstrapCodeUsedAt: row.BootstrapCodeUsedAt,
			DetectedHardware: row.DetectedHardware, ErrorCode: row.ErrorCode, ErrorMessage: row.ErrorMessage,
			ContainerLogsTail: row.ContainerLogsTail, FinishedAt: row.FinishedAt, WorkspaceID: row.WorkspaceID, ID: row.ID,
		})
		return err
	})
	if err != nil || row.State != "cancelled" {
		return row, err
	}
	if s.onboardingAfterCancelCommit != nil {
		s.onboardingAfterCancelCommit()
	}
	s.onboardingMu.Lock()
	stop := s.onboardingStops[id.String()]
	s.onboardingMu.Unlock()
	if stop != nil {
		stop()
	}
	revokePending := false
	if row.WorkerID.Valid {
		revokePending = s.revokeTrainingOnboardingWorker(ctx, ws, id, row.WorkerID) != nil
	}
	latestContext, cancelLatest := context.WithTimeout(context.Background(), 750*time.Millisecond)
	if latest, latestErr := s.Queries.GetTrainingWorkerOnboarding(latestContext, db.GetTrainingWorkerOnboardingParams{WorkspaceID: ws, ID: id}); latestErr == nil {
		row = latest
	} else if revokePending {
		row.ErrorMessage = "token_revoke_pending"
	}
	cancelLatest()
	return row, err
}

func (s *TrainingService) revokeTrainingOnboardingWorker(ctx context.Context, ws, onboardingID, fallbackWorkerID pgtype.UUID) error {
	policy := s.trainingOnboardingRevokePolicy()
	return s.runTrainingOnboardingRevocation(ctx, ws, onboardingID, fallbackWorkerID, policy.retryBudget, policy.cancelBudget, policy, true)
}

func (s *TrainingService) retryTrainingOnboardingWorkerRevocation(ws, onboardingID, fallbackWorkerID pgtype.UUID) error {
	policy := s.trainingOnboardingRevokePolicy()
	return s.runTrainingOnboardingRevocation(context.Background(), ws, onboardingID, fallbackWorkerID, policy.retryBudget, policy.retryBudget, policy, true)
}

func (s *TrainingService) joinTrainingOnboardingWorkerRevocation(ws, onboardingID, fallbackWorkerID pgtype.UUID) error {
	policy := s.trainingOnboardingRevokePolicy()
	return s.runTrainingOnboardingRevocation(context.Background(), ws, onboardingID, fallbackWorkerID, policy.retryBudget, trainingOnboardingCancelJoinMaxWait, policy, false)
}

func (s *TrainingService) runTrainingOnboardingRevocation(ctx context.Context, ws, onboardingID, fallbackWorkerID pgtype.UUID, flightBudget, waitBudget time.Duration, policy trainingOnboardingRevokePolicy, startIfMissing bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if flightBudget <= 0 {
		flightBudget = policy.retryBudget
	}
	if waitBudget <= 0 {
		waitBudget = flightBudget
	}
	flightContext, cancelFlight := context.WithTimeout(context.WithoutCancel(ctx), flightBudget)
	waitContext, cancelWait := context.WithTimeout(ctx, waitBudget)
	key := onboardingID.String()
	s.onboardingRevokeFlightsMu.Lock()
	if s.onboardingRevokeFlights == nil {
		s.onboardingRevokeFlights = make(map[string]*trainingOnboardingRevokeFlight)
	}
	flight := s.onboardingRevokeFlights[key]
	if flight == nil && startIfMissing {
		flight = &trainingOnboardingRevokeFlight{done: make(chan struct{}), cancel: cancelFlight}
		s.onboardingRevokeFlights[key] = flight
		s.onboardingRevokeFlightsMu.Unlock()
		defer cancelWait()
		go func() {
			defer cancelFlight()
			err := s.revokeTrainingOnboardingWorkerWithinBudget(flightContext, ws, onboardingID, fallbackWorkerID, policy)
			if err == nil {
				s.clearTrainingOnboardingRevocationPending(ws, onboardingID)
			} else {
				slog.Warn("training onboarding worker token revocation failed", "workspace_id", ws.String(), "worker_id", fallbackWorkerID.String(), "error", RedactTrainingText(err.Error()))
				s.markTrainingOnboardingRevocationPending(ws, onboardingID)
			}
			s.onboardingRevokeFlightsMu.Lock()
			flight.err = err
			if s.onboardingRevokeFlights[key] == flight {
				delete(s.onboardingRevokeFlights, key)
			}
			close(flight.done)
			s.onboardingRevokeFlightsMu.Unlock()
		}()
		select {
		case <-flight.done:
			return flight.err
		case <-waitContext.Done():
			select {
			case <-flight.done:
				return flight.err
			default:
				return waitContext.Err()
			}
		}
	}
	s.onboardingRevokeFlightsMu.Unlock()
	cancelFlight()
	if flight == nil {
		cancelWait()
		return nil
	}
	defer cancelWait()
	select {
	case <-flight.done:
		return flight.err
	case <-waitContext.Done():
		select {
		case <-flight.done:
			return flight.err
		default:
			return waitContext.Err()
		}
	}
}

func (s *TrainingService) revokeTrainingOnboardingWorkerWithinBudget(ctx context.Context, ws, onboardingID, fallbackWorkerID pgtype.UUID, policy trainingOnboardingRevokePolicy) error {
	workerID := fallbackWorkerID
	if !workerID.Valid {
		if current, err := s.Queries.GetTrainingWorkerOnboarding(ctx, db.GetTrainingWorkerOnboardingParams{WorkspaceID: ws, ID: onboardingID}); err == nil {
			workerID = current.WorkerID
		}
		if !workerID.Valid {
			return errors.New("onboarding has no persisted worker id")
		}
	}

	backoff := policy.initialBackoff
	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			if lastErr != nil {
				return lastErr
			}
			return err
		}
		attemptTimeout := policy.attemptTimeout
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < attemptTimeout {
			attemptTimeout = time.Until(deadline)
		}
		if attemptTimeout <= 0 {
			return context.DeadlineExceeded
		}
		attemptContext, cancelAttempt := context.WithTimeout(ctx, attemptTimeout)
		if current, err := s.Queries.GetTrainingWorkerOnboarding(attemptContext, db.GetTrainingWorkerOnboardingParams{WorkspaceID: ws, ID: onboardingID}); err == nil && current.WorkerID.Valid {
			workerID = current.WorkerID
		}
		if !workerID.Valid {
			lastErr = errors.New("onboarding has no persisted worker id")
			cancelAttempt()
		} else {
			worker, err := s.Queries.GetTrainingWorker(attemptContext, db.GetTrainingWorkerParams{WorkspaceID: ws, ID: workerID})
			if err == nil && worker.State == "revoked" {
				cancelAttempt()
				return nil
			}
			if err != nil {
				lastErr = err
			} else {
				revokeErr := error(nil)
				if s.onboardingRevokeAttempt != nil {
					revokeErr = s.onboardingRevokeAttempt(attemptContext, ws, workerID)
				}
				if revokeErr == nil {
					var revoked db.TrainingWorker
					revoked, revokeErr = s.RevokeWorker(attemptContext, ws, workerID)
					if revokeErr == nil && revoked.State == "revoked" {
						cancelAttempt()
						return nil
					}
					if revokeErr == nil {
						revokeErr = fmt.Errorf("worker revoke returned state %q", revoked.State)
					}
				}
				lastErr = revokeErr
			}
			cancelAttempt()
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			if lastErr == nil {
				lastErr = ctx.Err()
			}
			return lastErr
		case <-timer.C:
		}
		if backoff < policy.maximumBackoff {
			backoff *= 2
			if backoff > policy.maximumBackoff {
				backoff = policy.maximumBackoff
			}
		}
	}
}

func (s *TrainingService) markTrainingOnboardingRevocationPending(ws, onboardingID pgtype.UUID) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := s.Queries.MarkTrainingWorkerOnboardingTokenRevokePending(ctx, db.MarkTrainingWorkerOnboardingTokenRevokePendingParams{WorkspaceID: ws, ID: onboardingID})
	if err != nil {
		slog.Warn("training onboarding token revocation status could not be persisted", "workspace_id", ws.String(), "onboarding_id", onboardingID.String(), "error", RedactTrainingText(err.Error()))
	}
}

func (s *TrainingService) clearTrainingOnboardingRevocationPending(ws, onboardingID pgtype.UUID) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := s.Queries.ClearTrainingWorkerOnboardingTokenRevokePending(ctx, db.ClearTrainingWorkerOnboardingTokenRevokePendingParams{WorkspaceID: ws, ID: onboardingID})
	if err != nil {
		slog.Warn("training onboarding token revocation status could not be cleared", "workspace_id", ws.String(), "onboarding_id", onboardingID.String(), "error", RedactTrainingText(err.Error()))
	}
}

func (s *TrainingService) reconcileTrainingOnboardingPendingRevocations(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !s.onboardingReconcileMu.TryLock() {
		return 0, nil
	}
	defer s.onboardingReconcileMu.Unlock()

	reconcileContext, cancelReconcile := context.WithTimeout(ctx, trainingOnboardingPendingReconcileBudget)
	defer cancelReconcile()
	reconciled := 0
	for {
		if err := reconcileContext.Err(); err != nil {
			return reconciled, err
		}
		rows, err := s.Queries.ClaimNextPendingTrainingWorkerOnboardingRevocation(reconcileContext)
		if err != nil {
			return reconciled, err
		}
		if len(rows) == 0 {
			return reconciled, nil
		}
		row := rows[0]
		policy := s.trainingOnboardingRevokePolicy()
		rowBudget := trainingOnboardingPendingRevokeRowBudget
		if policy.retryBudget < rowBudget {
			rowBudget = policy.retryBudget
		}
		rowContext, cancelRow := context.WithTimeout(reconcileContext, rowBudget)
		revokeErr := s.runTrainingOnboardingRevocation(rowContext, row.WorkspaceID, row.ID, row.WorkerID, rowBudget, rowBudget, policy, true)
		cancelRow()
		if revokeErr != nil {
			if reconcileContext.Err() != nil {
				return reconciled, reconcileContext.Err()
			}
			continue
		}
		reconciled++
	}
}

func (s *TrainingService) trainingOnboardingCleanupTimeout() time.Duration {
	if s.Onboarding.CleanupTimeout > 0 {
		return s.Onboarding.CleanupTimeout
	}
	return trainingOnboardingDefaultCleanupTimeout
}

func (s *TrainingService) runTrainingWorkerOnboarding(ctx context.Context, row db.TrainingWorkerOnboarding, in TrainingOnboardingRequest, password, privateKey, passphrase []byte) error {
	row.State = "running"
	if _, err := s.saveTrainingWorkerOnboarding(ctx, row); err != nil {
		return err
	}
	if err := ValidateTrainingOnboardingTarget(in.TargetHost, row.TargetPort, s.trainingOnboardingConfig().AllowedCIDRs); err != nil {
		return err
	}
	if err := s.updateOnboardingStep(ctx, &row, "preflight", "running", nil, nil); err != nil {
		return err
	}
	var observedFingerprint string
	sshConfig, err := trainingSSHConfig(in, password, privateKey, passphrase, &observedFingerprint)
	if err != nil {
		return onboardingError("ssh_auth_config_failed", err)
	}
	address := net.JoinHostPort(strings.Trim(in.TargetHost, "[]"), strconv.Itoa(int(row.TargetPort)))
	client, err := s.trainingOnboardingConfig().SSHDialer(ctx, address, sshConfig)
	if err != nil {
		return onboardingError("ssh_authentication_failed", errors.New(RedactTrainingText(err.Error())))
	}
	remoteRun := &trainingOnboardingRemoteRun{
		service: s, client: client, workspaceID: row.WorkspaceID, onboardingID: row.ID,
		hostDataDir: row.HostDataDir, closedDone: make(chan struct{}),
	}
	s.onboardingMu.Lock()
	if s.onboardingRemoteRuns == nil {
		s.onboardingRemoteRuns = make(map[string]*trainingOnboardingRemoteRun)
	}
	s.onboardingRemoteRuns[row.ID.String()] = remoteRun
	s.onboardingMu.Unlock()
	defer func() {
		remoteRun.closeAfterFinalStatusCheck(ctx.Err() != nil, row.WorkerID)
	}()

	hardware, hostname, dockerGID, err := s.trainingOnboardingPreflight(ctx, client, row.HostDataDir, observedFingerprint)
	if err != nil {
		return err
	}
	if err := s.updateOnboardingStep(ctx, &row, "preflight", "succeeded", map[string]any{"host_key_fingerprint": observedFingerprint, "hostname": hostname, "docker_gid": dockerGID, "compute_type": hardware.ComputeType, "gpu_count": len(hardware.GPUs)}, nil); err != nil {
		return err
	}
	row.DetectedHardware, _ = json.Marshal(hardware)
	maxJobs := row.MaxParallelJobs
	if in.MaxParallelJobs == 0 {
		maxJobs = int32(len(hardware.GPUs))
		if maxJobs < 1 {
			maxJobs = 1
		}
		if maxJobs > 16 {
			maxJobs = 16
		}
		row.MaxParallelJobs = maxJobs
	}
	if row.NodeName == "" {
		row.NodeName = sanitizeTrainingOnboardingText(hostname, 120)
	}
	if err := s.updateOnboardingStep(ctx, &row, "register", "running", nil, nil); err != nil {
		return err
	}
	credential, registeredRow, err := s.registerTrainingOnboardingWorker(ctx, row.WorkspaceID, row.ID, TrainingWorkerRegistration{NodeName: row.NodeName, Hostname: hostname, Labels: trainingLabels(row.Labels), Hardware: hardware, WorkerVersion: "onboarding-m1", MaxParallelJobs: maxJobs})
	if err != nil {
		return onboardingError("register_failed", err)
	}
	row = registeredRow
	if s.onboardingAfterRegister != nil {
		s.onboardingAfterRegister(credential)
	}
	if err := s.updateOnboardingStep(ctx, &row, "register", "succeeded", map[string]any{"worker_id": credential.Worker.ID.String(), "generation": credential.Worker.TokenGeneration}, nil); err != nil {
		return err
	}
	token := []byte(credential.Token)
	defer clearTrainingBytes(token)
	credential.Token = ""

	if err := s.updateOnboardingStep(ctx, &row, "prepare_host", "running", nil, nil); err != nil {
		return err
	}
	if err := s.prepareTrainingWorkerHost(ctx, client, row.HostDataDir); err != nil {
		return onboardingError("prepare_host_failed", err)
	}
	if err := s.updateOnboardingStep(ctx, &row, "prepare_host", "succeeded", nil, nil); err != nil {
		return err
	}
	if err := s.updateOnboardingStep(ctx, &row, "prepare_images", "running", nil, nil); err != nil {
		return err
	}
	if err := s.prepareTrainingWorkerImages(ctx, client, credential.Worker, token, dockerGID); err != nil {
		return onboardingError("prepare_images_failed", err)
	}
	if err := s.updateOnboardingStep(ctx, &row, "prepare_images", "succeeded", nil, nil); err != nil {
		return err
	}
	if err := s.updateOnboardingStep(ctx, &row, "start_worker", "running", nil, nil); err != nil {
		return err
	}
	if err := s.startTrainingWorker(ctx, client, row, credential, token, dockerGID); err != nil {
		return onboardingError("start_worker_failed", err)
	}
	if err := s.updateOnboardingStep(ctx, &row, "start_worker", "succeeded", nil, nil); err != nil {
		return err
	}
	if err := s.waitTrainingWorkerHeartbeat(ctx, client, &row); err != nil {
		return err
	}
	row.State = "succeeded"
	row.CurrentStep = "wait_heartbeat"
	row.FinishedAt = trainingTime(s.now())
	_, err = s.saveTrainingWorkerOnboarding(ctx, row)
	return err
}

func trainingLabels(raw []byte) map[string]string {
	labels := map[string]string{}
	_ = json.Unmarshal(raw, &labels)
	return labels
}

func trainingSSHConfig(in TrainingOnboardingRequest, password, privateKey, passphrase []byte, observed *string) (*ssh.ClientConfig, error) {
	callback := func(_ string, _ net.Addr, key ssh.PublicKey) error {
		fingerprint := ssh.FingerprintSHA256(key)
		*observed = fingerprint
		expected := strings.TrimSpace(in.ExpectedHostKeyFingerprint)
		if expected != "" {
			if !strings.HasPrefix(expected, "SHA256:") {
				expected = "SHA256:" + expected
			}
			if expected != fingerprint {
				return fmt.Errorf("host key fingerprint mismatch")
			}
			return nil
		}
		if !in.TrustOnFirstUse {
			return fmt.Errorf("host key fingerprint or trust_on_first_use is required")
		}
		return nil
	}
	config := &ssh.ClientConfig{User: strings.TrimSpace(in.SSHUser), HostKeyCallback: callback, Timeout: 15 * time.Second}
	if len(privateKey) > 0 {
		var signer ssh.Signer
		var err error
		if len(passphrase) > 0 {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(privateKey, passphrase)
		} else {
			signer, err = ssh.ParsePrivateKey(privateKey)
		}
		if err != nil {
			return nil, err
		}
		config.Auth = append(config.Auth, ssh.PublicKeys(signer))
	}
	if len(password) > 0 {
		config.Auth = append(config.Auth, ssh.Password(string(password)))
	}
	if len(config.Auth) == 0 {
		return nil, fmt.Errorf("ssh credentials are missing")
	}
	return config, nil
}

func runTrainingRemote(ctx context.Context, client TrainingSSHClient, command string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	type sessionResult struct {
		session TrainingSSHSession
		err     error
	}
	sessionReady := make(chan sessionResult, 1)
	go func() {
		session, err := client.NewSession()
		sessionReady <- sessionResult{session: session, err: err}
	}()
	var session TrainingSSHSession
	select {
	case result := <-sessionReady:
		if result.err != nil {
			return "", redactTrainingRemoteError(result.err)
		}
		session = result.session
	case <-ctx.Done():
		go func() {
			result := <-sessionReady
			if result.session != nil {
				_ = result.session.Close()
			}
		}()
		return "", ctx.Err()
	}
	type result struct {
		output []byte
		err    error
	}
	done := make(chan result, 1)
	go func() {
		output, err := session.CombinedOutput(command)
		done <- result{output: output, err: err}
	}()
	select {
	case result := <-done:
		go func() { _ = session.Close() }()
		if result.err != nil {
			return RedactTrainingText(string(result.output)), redactTrainingRemoteError(result.err)
		}
		return string(result.output), nil
	case <-ctx.Done():
		go func() { _ = session.Close() }()
		return "", ctx.Err()
	}
}

func redactTrainingRemoteError(err error) error {
	if err == nil {
		return err
	}
	message := RedactTrainingText(err.Error())
	if message == "" {
		message = "remote command failed"
	}
	return redactedTrainingRemoteError{cause: err, message: message}
}

type redactedTrainingRemoteError struct {
	cause   error
	message string
}

func (e redactedTrainingRemoteError) Error() string { return e.message }

func (e redactedTrainingRemoteError) Unwrap() error { return e.cause }

func trainingShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func trainingComposeEnvValue(value string) (string, error) {
	if strings.ContainsAny(value, "\r\n\x00") {
		return "", ErrTrainingOnboardingInvalidInput
	}
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	value = strings.ReplaceAll(value, `$`, `$$`)
	return `"` + value + `"`, nil
}

func writeTrainingRemoteFile(ctx context.Context, client TrainingSSHClient, filename string, content []byte) error {
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	stdin, err := session.StdinPipe()
	if err != nil {
		return err
	}
	command := "umask 077; cat > " + trainingShellQuote(filename) + "; chmod 600 " + trainingShellQuote(filename)
	if err := session.Start(command); err != nil {
		return err
	}
	writeErr := make(chan error, 1)
	go func() {
		_, err := stdin.Write(content)
		_ = stdin.Close()
		writeErr <- err
	}()
	waitErr := make(chan error, 1)
	go func() { waitErr <- session.Wait() }()
	select {
	case <-ctx.Done():
		_ = session.Close()
		return ctx.Err()
	case err := <-waitErr:
		if writeErr := <-writeErr; writeErr != nil {
			return writeErr
		}
		return err
	}
}

func (s *TrainingService) trainingOnboardingPreflight(ctx context.Context, client TrainingSSHClient, hostDataDir, fingerprint string) (TrainingHardware, string, string, error) {
	if _, err := runTrainingRemote(ctx, client, "docker info"); err != nil {
		return TrainingHardware{}, "", "", onboardingError("docker_unavailable", trainingOnboardingPreflightFailure("docker info", err))
	}
	runtimes, runtimeErr := runTrainingRemote(ctx, client, "docker info --format '{{json .Runtimes}}'")
	cpuCount := int32(1)
	if cpuOutput, cpuErr := runTrainingRemote(ctx, client, "nproc --all"); cpuErr == nil {
		cpuCount = parseTrainingCPUCount(cpuOutput)
	}
	hardware := cpuTrainingHardware(cpuCount)
	if runtimeErr == nil && hasTrainingNVIDIARuntime(runtimes) {
		if gpuOutput, gpuErr := runTrainingRemote(ctx, client, "nvidia-smi --query-gpu=index,uuid,name,memory.total,memory.free --format=csv,noheader,nounits"); gpuErr == nil {
			detected := parseTrainingSMI(gpuOutput)
			if len(detected.GPUs) > 0 {
				detected.ComputeType = "gpu"
				detected.CPUCount = cpuCount
				hardware = detected
			}
		}
	}
	hostname, err := runTrainingRemote(ctx, client, "hostname")
	if err != nil {
		return TrainingHardware{}, "", "", onboardingError("hostname_failed", err)
	}
	hostname = sanitizeTrainingOnboardingText(hostname, 255)
	dockerGID, err := runTrainingRemote(ctx, client, "stat -c '%g' /var/run/docker.sock")
	if err != nil {
		return TrainingHardware{}, "", "", onboardingError("docker_socket_failed", err)
	}
	dockerGID = strings.TrimSpace(dockerGID)
	if _, err := strconv.Atoi(dockerGID); err != nil {
		return TrainingHardware{}, "", "", onboardingError("docker_socket_failed", fmt.Errorf("invalid docker gid"))
	}
	disk, err := runTrainingRemote(ctx, client, "df -Pk "+trainingShellQuote(filepath.Dir(hostDataDir)))
	if err != nil || availableTrainingDiskBytes(disk) < 1<<30 {
		return TrainingHardware{}, "", "", onboardingError("disk_space_insufficient", trainingOnboardingPreflightFailure("insufficient disk space", err))
	}
	readyURL := strings.TrimRight(s.trainingOnboardingConfig().PlatformPublicURL, "/") + "/readyz"
	if _, err := runTrainingRemote(ctx, client, "curl -fsSL --max-time 15 "+trainingShellQuote(readyURL)); err != nil {
		return TrainingHardware{}, "", "", onboardingError("platform_unreachable", err)
	}
	hardware.DiskFreeBytes = availableTrainingDiskBytes(disk)
	return hardware, hostname, dockerGID, nil
}

func hasTrainingNVIDIARuntime(output string) bool {
	var runtimes map[string]json.RawMessage
	if err := json.Unmarshal([]byte(output), &runtimes); err != nil || runtimes == nil {
		return false
	}
	for name := range runtimes {
		if strings.EqualFold(name, "nvidia") {
			return true
		}
	}
	return false
}

func trainingOnboardingPreflightFailure(reason string, err error) error {
	if err == nil {
		return fmt.Errorf("%w: %s", ErrTrainingOnboardingPreflight, reason)
	}
	return errors.Join(ErrTrainingOnboardingPreflight, fmt.Errorf("%s: %w", reason, err))
}

const maxTrainingOnboardingGPUDevices = 16

func cpuTrainingHardware(cpuCount int32) TrainingHardware {
	if cpuCount < 1 || cpuCount > 256 {
		cpuCount = 1
	}
	return TrainingHardware{ComputeType: "cpu", CPUCount: cpuCount, OrderedIndices: []int32{}, AvailableIndices: []int32{}, GPUs: []TrainingGPU{}, P2PMatrix: [][]bool{}}
}

func parseTrainingCPUCount(raw string) int32 {
	count, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 32)
	if err != nil {
		return 1
	}
	return cpuTrainingHardware(int32(count)).CPUCount
}

func parseTrainingSMI(raw string) TrainingHardware {
	hardware := TrainingHardware{ComputeType: "gpu", OrderedIndices: []int32{}, GPUs: []TrainingGPU{}, P2PMatrix: [][]bool{}}
	for _, line := range strings.Split(raw, "\n") {
		parts := strings.Split(line, ",")
		if len(parts) < 5 {
			continue
		}
		index, indexErr := strconv.Atoi(strings.TrimSpace(parts[0]))
		total, totalErr := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64)
		free, freeErr := strconv.ParseInt(strings.TrimSpace(parts[4]), 10, 64)
		if indexErr != nil || totalErr != nil || freeErr != nil {
			continue
		}
		uuid := sanitizeTrainingOnboardingText(parts[1], 128)
		model := sanitizeTrainingOnboardingText(parts[2], 256)
		if uuid == "" {
			continue
		}
		if len(hardware.GPUs) >= maxTrainingOnboardingGPUDevices {
			break
		}
		hardware.OrderedIndices = append(hardware.OrderedIndices, int32(index))
		hardware.GPUs = append(hardware.GPUs, TrainingGPU{Index: int32(index), UUID: uuid, Model: model, MemoryBytes: total * 1024 * 1024, FreeMemoryBytes: free * 1024 * 1024})
	}
	hardware.P2PMatrix = make([][]bool, len(hardware.GPUs))
	for index := range hardware.P2PMatrix {
		hardware.P2PMatrix[index] = make([]bool, len(hardware.GPUs))
		hardware.P2PMatrix[index][index] = true
	}
	return hardware
}

func sanitizeTrainingOnboardingText(value string, maxBytes int) string {
	return truncateTrainingOnboardingText(strings.TrimSpace(RedactTrainingText(strings.TrimSpace(value))), maxBytes)
}

func truncateTrainingOnboardingText(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	value = strings.ToValidUTF8(value, "\uFFFD")
	if len(value) <= maxBytes {
		return value
	}
	end := 0
	for end < len(value) {
		_, size := utf8.DecodeRuneInString(value[end:])
		if end+size > maxBytes {
			break
		}
		end += size
	}
	return value[:end]
}

func availableTrainingDiskBytes(raw string) int64 {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) < 2 {
		return 0
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		return 0
	}
	available, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || available < 0 {
		return 0
	}
	return available * 1024
}

func (s *TrainingService) prepareTrainingWorkerHost(ctx context.Context, client TrainingSSHClient, hostDataDir string) error {
	if !filepath.IsAbs(hostDataDir) || strings.ContainsAny(hostDataDir, "\r\n") {
		return ErrTrainingOnboardingInvalidInput
	}
	_, err := runTrainingRemote(ctx, client, "mkdir -p "+trainingShellQuote(filepath.Join(hostDataDir, "cache"))+" "+trainingShellQuote(filepath.Join(hostDataDir, "pretrained"))+" "+trainingShellQuote(filepath.Join(hostDataDir, "worker-config"))+" "+trainingShellQuote(filepath.Join(hostDataDir, "deploy"))+" && chown -R 10001:10001 "+trainingShellQuote(hostDataDir))
	return err
}

func loadTrainingImageManifest(dir string) (TrainingImageManifest, error) {
	var manifest TrainingImageManifest
	data, err := os.ReadFile(filepath.Join(dir, "IMAGES_MANIFEST.json"))
	if err != nil {
		return manifest, err
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, err
	}
	if len(manifest.Bundles) == 0 {
		manifest.Bundles = manifest.Images
	}
	return manifest, nil
}

func findTrainingImageBundle(manifest TrainingImageManifest, image string) (TrainingImageBundle, bool) {
	for _, bundle := range manifest.Bundles {
		if bundle.Image == image || bundle.Name == image || bundle.Filename == image {
			return bundle, true
		}
	}
	return TrainingImageBundle{}, false
}

func safeTrainingImageBundleName(value string) bool {
	return value != "" && filepath.Base(value) == value && value != "." && value != ".." && !strings.ContainsAny(value, `/\\`) && !strings.Contains(value, "..")
}

func (s *TrainingService) prepareTrainingWorkerImages(ctx context.Context, client TrainingSSHClient, worker db.TrainingWorker, token []byte, dockerGID string) error {
	config := s.trainingOnboardingConfig()
	manifest, manifestErr := loadTrainingImageManifest(config.ImageBundlesDir)
	for _, image := range []string{config.WorkerImage, config.RuntimeImage} {
		if _, err := runTrainingRemote(ctx, client, "docker image inspect "+trainingShellQuote(image)); err == nil {
			continue
		}
		bundle, found := findTrainingImageBundle(manifest, image)
		if manifestErr == nil && found {
			if err := s.streamTrainingImageBundle(ctx, client, worker, token, bundle); err != nil {
				return err
			}
			continue
		}
		if _, err := runTrainingRemote(ctx, client, "docker pull "+trainingShellQuote(image)); err != nil {
			return err
		}
	}
	_ = dockerGID
	return nil
}

func (s *TrainingService) streamTrainingImageBundle(ctx context.Context, client TrainingSSHClient, worker db.TrainingWorker, token []byte, bundle TrainingImageBundle) error {
	if !safeTrainingImageBundleName(bundle.Name) || !trainingDigestValid(strings.ToLower(bundle.SHA256)) {
		return fmt.Errorf("invalid image bundle name")
	}
	endpoint := strings.TrimRight(s.trainingOnboardingConfig().PlatformPublicURL, "/") + "/api/training-workers/v1/bundles/images/" + bundle.Name
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	setTrainingWorkerAuthHeaders(req, worker, string(token))
	httpClient := *s.trainingOnboardingConfig().HTTPClient
	// The default client has a short control-plane timeout. Image bundles can
	// legitimately exceed it, so cancellation is owned by the request context.
	httpClient.Timeout = 0
	response, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("image bundle request returned HTTP %d", response.StatusCode)
	}
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	stdin, err := session.StdinPipe()
	if err != nil {
		return err
	}
	remoteFile := "/tmp/aimodel-image-bundle-" + bundle.SHA256[:16]
	command := "set -eu; trap 'rm -f " + trainingShellQuote(remoteFile) + "' EXIT; cat > " + trainingShellQuote(remoteFile) + "; actual=$(sha256sum " + trainingShellQuote(remoteFile) + " | awk '{print $1}'); test \"$actual\" = " + trainingShellQuote(strings.ToLower(bundle.SHA256)) + "; gzip -dc " + trainingShellQuote(remoteFile) + " | docker load"
	if err := session.Start(command); err != nil {
		return err
	}
	hash := sha256.New()
	copyDone := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(io.MultiWriter(stdin, hash), response.Body)
		_ = stdin.Close()
		copyDone <- copyErr
	}()
	var copyErr error
	select {
	case copyErr = <-copyDone:
	case <-ctx.Done():
		_ = stdin.Close()
		_ = session.Close()
		return ctx.Err()
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- session.Wait() }()
	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-ctx.Done():
		_ = session.Close()
		return ctx.Err()
	}
	if copyErr != nil {
		return copyErr
	}
	if waitErr != nil {
		return waitErr
	}
	if !strings.EqualFold(bundle.SHA256, hex.EncodeToString(hash.Sum(nil))) {
		return fmt.Errorf("image bundle sha256 mismatch")
	}
	return nil
}

func setTrainingWorkerAuthHeaders(request *http.Request, worker db.TrainingWorker, token string) {
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-Training-Worker-ID", worker.ID.String())
	request.Header.Set("X-Training-Worker-Generation", strconv.Itoa(int(worker.TokenGeneration)))
}

const standardTrainingWorkerCompose = `services:
  training-worker:
    image: ${TRAINING_WORKER_IMAGE:?set TRAINING_WORKER_IMAGE}
    restart: unless-stopped
    env_file:
      - path: .env.worker
        required: false
    environment:
      PLATFORM_BASE_URL: ${PLATFORM_BASE_URL:?set PLATFORM_BASE_URL}
      TRAINING_RUNTIME_IMAGE: ${TRAINING_RUNTIME_IMAGE:?set TRAINING_RUNTIME_IMAGE}
      TRAINING_CACHE_DIR: /var/lib/aimodel/training/cache
      TRAINING_PRETRAINED_DIR: /var/lib/aimodel/training/pretrained
      TRAINING_ALLOW_NETWORK: "false"
      TRAINING_HOST_DATA_DIR: ${TRAINING_HOST_DATA_DIR:?set TRAINING_HOST_DATA_DIR}
      DOCKER_HOST: unix:///var/run/docker.sock
    logging:
      driver: json-file
      options:
        max-size: "20m"
        max-file: "5"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - ${TRAINING_HOST_DATA_DIR}:/var/lib/aimodel/training
      - ./worker-config:/etc/aimodel/training:ro
    group_add:
      - ${DOCKER_GID:-999}
    mem_limit: 1g
    cpus: 2
`

func (s *TrainingService) startTrainingWorker(ctx context.Context, client TrainingSSHClient, row db.TrainingWorkerOnboarding, credential TrainingWorkerCredential, token []byte, dockerGID string) error {
	config := s.trainingOnboardingConfig()
	deployDir := filepath.Join(row.HostDataDir, "deploy")
	composePath := filepath.Join(deployDir, "docker-compose.worker.yml")
	envPath := filepath.Join(deployDir, ".env.worker")
	labels := trainingLabels(row.Labels)
	labelParts := make([]string, 0, len(labels))
	for key, value := range labels {
		labelParts = append(labelParts, key+"="+value)
	}
	sort.Strings(labelParts)
	envEntries := []struct{ key, value string }{
		{key: "PLATFORM_BASE_URL", value: config.PlatformPublicURL},
		{key: "TRAINING_WORKER_IMAGE", value: config.WorkerImage},
		{key: "TRAINING_WORKER_ID", value: credential.Worker.ID.String()},
		{key: "TRAINING_WORKER_GENERATION", value: strconv.Itoa(int(credential.Worker.TokenGeneration))},
		{key: "TRAINING_WORKER_TOKEN", value: string(token)},
		{key: "TRAINING_WORKER_NODE_NAME", value: row.NodeName},
		{key: "TRAINING_WORKER_LABELS", value: strings.Join(labelParts, ",")},
		{key: "TRAINING_MAX_PARALLEL_JOBS", value: strconv.Itoa(int(row.MaxParallelJobs))},
		{key: "TRAINING_RUNTIME_IMAGE", value: config.RuntimeImage},
		{key: "TRAINING_HOST_DATA_DIR", value: row.HostDataDir},
		{key: "DOCKER_GID", value: dockerGID},
		{key: "TRAINING_ALLOW_NETWORK", value: "false"},
	}
	envLines := make([]string, 0, len(envEntries))
	for _, entry := range envEntries {
		value, err := trainingComposeEnvValue(entry.value)
		if err != nil {
			return err
		}
		envLines = append(envLines, entry.key+"="+value)
	}
	envContent := strings.Join(envLines, "\n") + "\n"
	if err := writeTrainingRemoteFile(ctx, client, composePath, []byte(standardTrainingWorkerCompose)); err != nil {
		return err
	}
	envBytes := []byte(envContent)
	defer clearTrainingBytes(envBytes)
	if err := writeTrainingRemoteFile(ctx, client, envPath, envBytes); err != nil {
		return err
	}
	_, err := runTrainingRemote(ctx, client, "docker compose -f "+trainingShellQuote(composePath)+" --env-file "+trainingShellQuote(envPath)+" up -d")
	return err
}

func (s *TrainingService) ValidateTrainingWorkerBootstrapCode(ctx context.Context, code string) error {
	_, err := s.TrainingWorkerBootstrap(ctx, code)
	return err
}

func (s *TrainingService) TrainingWorkerBootstrap(ctx context.Context, code string) (db.TrainingWorkerOnboarding, error) {
	if len(code) != 64 {
		return db.TrainingWorkerOnboarding{}, ErrTrainingOnboardingCode
	}
	row, err := s.Queries.GetTrainingWorkerOnboardingByCode(ctx, pgtype.Text{String: trainingOnboardingHash(code), Valid: true})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.TrainingWorkerOnboarding{}, ErrTrainingOnboardingCode
	}
	return row, err
}

func (s *TrainingService) waitTrainingWorkerHeartbeat(ctx context.Context, client TrainingSSHClient, row *db.TrainingWorkerOnboarding) error {
	if err := s.updateOnboardingStep(ctx, row, "wait_heartbeat", "running", nil, nil); err != nil {
		return err
	}
	deadline := time.NewTimer(s.trainingOnboardingConfig().HeartbeatTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		worker, err := s.Queries.GetTrainingWorker(ctx, db.GetTrainingWorkerParams{WorkspaceID: row.WorkspaceID, ID: row.WorkerID})
		if err == nil && worker.State == "active" {
			return s.updateOnboardingStep(ctx, row, "wait_heartbeat", "succeeded", map[string]any{"worker_state": worker.State}, nil)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			deployDir := filepath.Join(row.HostDataDir, "deploy")
			logs, _ := runTrainingRemote(context.Background(), client, "docker compose -f "+trainingShellQuote(filepath.Join(deployDir, "docker-compose.worker.yml"))+" --env-file "+trainingShellQuote(filepath.Join(deployDir, ".env.worker"))+" logs --tail=50 training-worker")
			row.ContainerLogsTail = RedactTrainingText(logs)
			row.State = "failed"
			row.ErrorCode = "heartbeat_timeout"
			row.ErrorMessage = "training worker heartbeat timed out"
			row.FinishedAt = trainingTime(s.now())
			_ = s.updateOnboardingStep(context.Background(), row, "wait_heartbeat", "failed", nil, onboardingError("heartbeat_timeout", errors.New("training worker heartbeat timed out")))
			return onboardingError("heartbeat_timeout", errors.New("training worker heartbeat timed out"))
		case <-ticker.C:
		}
	}
}

func (s *TrainingService) ExchangeTrainingWorkerBootstrap(ctx context.Context, code string, registration TrainingWorkerBootstrapRegistration) (TrainingWorkerBootstrapResponse, error) {
	if len(code) != 64 {
		return TrainingWorkerBootstrapResponse{}, ErrTrainingOnboardingCode
	}
	token, err := trainingToken()
	if err != nil {
		return TrainingWorkerBootstrapResponse{}, err
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return TrainingWorkerBootstrapResponse{}, err
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	candidate, err := q.GetTrainingWorkerOnboardingByCode(ctx, pgtype.Text{String: trainingOnboardingHash(code), Valid: true})
	if errors.Is(err, pgx.ErrNoRows) {
		return TrainingWorkerBootstrapResponse{}, ErrTrainingOnboardingCode
	}
	if err != nil {
		return TrainingWorkerBootstrapResponse{}, err
	}
	if _, err := q.LockWorkspaceForChatSessionCreate(ctx, candidate.WorkspaceID); err != nil {
		return TrainingWorkerBootstrapResponse{}, err
	}
	row, err := q.ConsumeTrainingWorkerOnboardingCode(ctx, pgtype.Text{String: trainingOnboardingHash(code), Valid: true})
	if errors.Is(err, pgx.ErrNoRows) {
		return TrainingWorkerBootstrapResponse{}, ErrTrainingOnboardingCode
	}
	if err != nil {
		return TrainingWorkerBootstrapResponse{}, err
	}
	labels := trainingLabels(row.Labels)
	hardware := registration.Hardware
	maxJobs := row.MaxParallelJobs
	if maxJobs < 1 {
		maxJobs = int32(len(hardware.GPUs))
		if maxJobs < 1 {
			maxJobs = 1
		}
	}
	if maxJobs > 16 {
		maxJobs = 16
	}
	nodeName := row.NodeName
	if nodeName == "" {
		nodeName = strings.TrimSpace(registration.Hostname)
	}
	if nodeName == "" {
		nodeName = "training-worker"
	}
	workerRegistration := TrainingWorkerRegistration{NodeName: nodeName, Hostname: registration.Hostname, Labels: labels, Hardware: hardware, WorkerVersion: "onboarding-m1", MaxParallelJobs: maxJobs}
	if !validTrainingWorkerInput(workerRegistration) {
		return TrainingWorkerBootstrapResponse{}, ErrTrainingInvalid
	}
	credential, err := s.registerWorkerWithQueries(ctx, q, row.WorkspaceID, workerRegistration, token)
	if err != nil {
		return TrainingWorkerBootstrapResponse{}, err
	}
	row.WorkerID = credential.Worker.ID
	row.NodeName = RedactTrainingText(nodeName)
	row.MaxParallelJobs = maxJobs
	row.CurrentStep = "register"
	row.State = "succeeded"
	row.FinishedAt = trainingTime(s.now())
	var steps []TrainingOnboardingStep
	if json.Unmarshal(row.Steps, &steps) != nil {
		steps = []TrainingOnboardingStep{}
	}
	completedAt := s.now().Format(time.RFC3339Nano)
	steps = append(steps, TrainingOnboardingStep{Name: "register", State: "succeeded", StartedAt: completedAt, FinishedAt: completedAt, Metadata: map[string]any{"worker_id": credential.Worker.ID.String(), "generation": credential.Worker.TokenGeneration}})
	row.Steps, _ = json.Marshal(steps)
	if _, err := q.SaveTrainingWorkerOnboarding(ctx, db.SaveTrainingWorkerOnboardingParams{
		WorkerID: row.WorkerID, State: row.State, TargetHost: row.TargetHost, TargetPort: row.TargetPort,
		NodeName: row.NodeName, Labels: row.Labels, MaxParallelJobs: row.MaxParallelJobs, HostDataDir: row.HostDataDir,
		CurrentStep: row.CurrentStep, Steps: row.Steps, BootstrapCodeHash: row.BootstrapCodeHash,
		BootstrapCodeExpiresAt: row.BootstrapCodeExpiresAt, BootstrapCodeUsedAt: row.BootstrapCodeUsedAt,
		DetectedHardware: row.DetectedHardware, ErrorCode: row.ErrorCode, ErrorMessage: row.ErrorMessage,
		ContainerLogsTail: row.ContainerLogsTail, FinishedAt: row.FinishedAt, WorkspaceID: row.WorkspaceID, ID: row.ID,
	}); err != nil {
		return TrainingWorkerBootstrapResponse{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TrainingWorkerBootstrapResponse{}, err
	}
	config := s.trainingOnboardingConfig()
	return TrainingWorkerBootstrapResponse{
		WorkerID: credential.Worker.ID, Generation: credential.Worker.TokenGeneration, Token: credential.Token,
		PlatformBaseURL: config.PlatformPublicURL, WorkerImage: config.WorkerImage, RuntimeImage: config.RuntimeImage,
		OfflineBundlesAvailable:    trainingManifestAvailable(config.ImageBundlesDir, "IMAGES_MANIFEST.json"),
		PretrainedWeightsAvailable: trainingManifestAvailable(config.PretrainedDir, "PRETRAINED_WEIGHTS_MANIFEST.json"),
		HostDataDir:                row.HostDataDir, NodeName: row.NodeName, Labels: labels, MaxParallelJobs: maxJobs,
	}, nil
}

func (s *TrainingService) TrainingPlatformConfig() map[string]any {
	config := s.trainingOnboardingConfig()
	return map[string]any{
		"platform_public_url": config.PlatformPublicURL, "worker_image": config.WorkerImage, "runtime_image": config.RuntimeImage,
		"offline_bundles_available":    trainingManifestAvailable(config.ImageBundlesDir, "IMAGES_MANIFEST.json"),
		"pretrained_weights_available": trainingManifestAvailable(config.PretrainedDir, "PRETRAINED_WEIGHTS_MANIFEST.json"),
	}
}

func trainingManifestAvailable(directory, filename string) bool {
	if directory == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(directory, filename))
	return err == nil && info.Mode().IsRegular()
}

func TrainingWorkerOnboardingView(row db.TrainingWorkerOnboarding) map[string]any {
	var steps any
	if json.Unmarshal(row.Steps, &steps) != nil {
		steps = []any{}
	}
	var hardware any
	if json.Unmarshal(row.DetectedHardware, &hardware) != nil {
		hardware = map[string]any{}
	}
	return map[string]any{
		"id": row.ID, "workspace_id": row.WorkspaceID, "worker_id": row.WorkerID, "mode": row.Mode, "state": row.State,
		"target_host": row.TargetHost, "target_port": row.TargetPort, "node_name": row.NodeName, "labels": json.RawMessage(row.Labels),
		"max_parallel_jobs": row.MaxParallelJobs, "host_data_dir": row.HostDataDir, "current_step": row.CurrentStep,
		"steps": steps, "detected_hardware": hardware, "error_code": row.ErrorCode, "error_message": row.ErrorMessage,
		"bootstrap_code_expires_at": row.BootstrapCodeExpiresAt,
		"container_logs_tail":       row.ContainerLogsTail, "created_at": row.CreatedAt, "updated_at": row.UpdatedAt, "finished_at": row.FinishedAt,
	}
}
