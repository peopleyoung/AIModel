package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"golang.org/x/crypto/ssh"
)

func TestValidateTrainingOnboardingTargetAllowsPrivateNetworkOnly(t *testing.T) {
	for _, host := range []string{"10.20.30.40", "172.16.8.9", "192.168.1.10"} {
		if err := ValidateTrainingOnboardingTarget(host, 22, nil); err != nil {
			t.Errorf("private host %s was rejected: %v", host, err)
		}
	}
	for _, host := range []string{"127.0.0.1", "169.254.169.254", "0.0.0.0", "224.0.0.1", "8.8.8.8", "::1", "fe80::1"} {
		if err := ValidateTrainingOnboardingTarget(host, 22, nil); err == nil {
			t.Errorf("unsafe host %s was accepted", host)
		}
	}
}

func TestValidateTrainingOnboardingTargetUsesConfiguredCIDRs(t *testing.T) {
	if err := ValidateTrainingOnboardingTarget("198.51.100.10", 2222, []string{"198.51.100.0/24"}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateTrainingOnboardingTarget("10.20.30.40", 22, []string{"198.51.100.0/24"}); err == nil {
		t.Fatal("default private network was accepted after CIDR override")
	}
	if err := ValidateTrainingOnboardingTarget("10.20.30.40", 0, nil); err == nil {
		t.Fatal("invalid port was accepted")
	}
}

func TestTrainingWorkerOnboardingViewIncludesBootstrapExpiryWithoutCredential(t *testing.T) {
	expiresAt := time.Date(2026, time.December, 25, 12, 30, 0, 0, time.UTC)
	view := TrainingWorkerOnboardingView(db.TrainingWorkerOnboarding{
		BootstrapCodeHash:      pgtype.Text{String: "hashed-bootstrap-code", Valid: true},
		BootstrapCodeExpiresAt: pgtype.Timestamptz{Time: expiresAt, Valid: true},
		Labels:                 []byte(`{}`),
		Steps:                  []byte(`[]`),
		DetectedHardware:       []byte(`{}`),
	})
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err := json.Unmarshal(encoded, &response); err != nil {
		t.Fatal(err)
	}
	if response["bootstrap_code_expires_at"] != expiresAt.Format(time.RFC3339Nano) {
		t.Fatalf("bootstrap expiry = %#v, want %q", response["bootstrap_code_expires_at"], expiresAt.Format(time.RFC3339Nano))
	}
	if _, ok := response["bootstrap_code_hash"]; ok {
		t.Fatal("bootstrap code hash must not be exposed in onboarding view")
	}
	for _, credentialField := range []string{"bootstrap_code", "install_command"} {
		if _, ok := response[credentialField]; ok {
			t.Fatalf("onboarding view must not expose %s", credentialField)
		}
	}

	viewWithoutExpiry := TrainingWorkerOnboardingView(db.TrainingWorkerOnboarding{
		BootstrapCodeExpiresAt: pgtype.Timestamptz{Valid: false},
		Labels:                 []byte(`{}`),
		Steps:                  []byte(`[]`),
		DetectedHardware:       []byte(`{}`),
	})
	encodedWithoutExpiry, err := json.Marshal(viewWithoutExpiry)
	if err != nil {
		t.Fatal(err)
	}
	var responseWithoutExpiry map[string]any
	if err := json.Unmarshal(encodedWithoutExpiry, &responseWithoutExpiry); err != nil {
		t.Fatal(err)
	}
	if value, exists := responseWithoutExpiry["bootstrap_code_expires_at"]; !exists || value != nil {
		t.Fatalf("invalid bootstrap expiry = %#v (exists %v), want null", value, exists)
	}
	for _, credentialField := range []string{"bootstrap_code", "install_command"} {
		if _, ok := responseWithoutExpiry[credentialField]; ok {
			t.Fatalf("onboarding view without expiry must not expose %s", credentialField)
		}
	}
}

func TestTrainingShellQuoteDoesNotAllowCommandInjection(t *testing.T) {
	quoted := trainingShellQuote("/srv/aimodel/training; touch /tmp/should-not-exist")
	if quoted != "'/srv/aimodel/training; touch /tmp/should-not-exist'" {
		t.Fatalf("quoted path = %q", quoted)
	}
}

func TestStandardTrainingWorkerComposeHasGPUAndLogRotation(t *testing.T) {
	for _, fragment := range []string{
		"deploy:", "driver: nvidia", "count: all", "capabilities: [gpu]",
		"logging:", "driver: json-file", `max-size: "20m"`, `max-file: "5"`,
	} {
		if !strings.Contains(standardTrainingWorkerCompose, fragment) {
			t.Errorf("standard worker compose missing %q", fragment)
		}
	}
}

type mockTrainingSSHHandler func(command string, stdin []byte) (string, error)

type mockTrainingSSHServer struct {
	listener net.Listener
	config   *ssh.ServerConfig
	handler  mockTrainingSSHHandler
	password string
	mu       sync.Mutex
	commands []string
	done     chan struct{}
	once     sync.Once
}

type closeBlockingTrainingSSHClient struct {
	inner          TrainingSSHClient
	mu             sync.Mutex
	closing        bool
	closeStart     chan struct{}
	release        <-chan struct{}
	closeStartOnce sync.Once
}

type trackingTrainingSSHClient struct {
	inner    TrainingSSHClient
	mu       sync.Mutex
	closes   int
	closed   chan struct{}
	once     sync.Once
	sessions sync.WaitGroup
}

func (c *trackingTrainingSSHClient) NewSession() (TrainingSSHSession, error) {
	session, err := c.inner.NewSession()
	if err != nil {
		return nil, err
	}
	c.sessions.Add(1)
	return &trackingTrainingSSHSession{owner: c, inner: session}, nil
}

func (c *trackingTrainingSSHClient) Close() error {
	c.mu.Lock()
	c.closes++
	c.mu.Unlock()
	c.once.Do(func() { close(c.closed) })
	return c.inner.Close()
}

func (c *trackingTrainingSSHClient) closeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closes
}

func (c *trackingTrainingSSHClient) waitSessionsClosed(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		c.sessions.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

type trackingTrainingSSHSession struct {
	owner *trackingTrainingSSHClient
	inner TrainingSSHSession
	once  sync.Once
}

func (s *trackingTrainingSSHSession) StdinPipe() (io.WriteCloser, error) {
	return s.inner.StdinPipe()
}

func (s *trackingTrainingSSHSession) CombinedOutput(command string) ([]byte, error) {
	return s.inner.CombinedOutput(command)
}

func (s *trackingTrainingSSHSession) Start(command string) error { return s.inner.Start(command) }
func (s *trackingTrainingSSHSession) Wait() error                { return s.inner.Wait() }

func (s *trackingTrainingSSHSession) Close() error {
	var err error
	s.once.Do(func() {
		defer s.owner.sessions.Done()
		err = s.inner.Close()
	})
	return err
}

type blockingNewSessionTrainingSSHClient struct {
	release   <-chan struct{}
	started   chan struct{}
	mu        sync.Mutex
	calls     int
	closed    chan struct{}
	closeOnce sync.Once
}

func (c *blockingNewSessionTrainingSSHClient) NewSession() (TrainingSSHSession, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	select {
	case c.started <- struct{}{}:
	default:
	}
	<-c.release
	return nil, errors.New("released blocked NewSession")
}

func (c *blockingNewSessionTrainingSSHClient) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

func (c *blockingNewSessionTrainingSSHClient) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *closeBlockingTrainingSSHClient) NewSession() (TrainingSSHSession, error) {
	c.mu.Lock()
	closing := c.closing
	c.mu.Unlock()
	if closing {
		return nil, errors.New("mock SSH client is closing")
	}
	return c.inner.NewSession()
}

func (c *closeBlockingTrainingSSHClient) Close() error {
	c.mu.Lock()
	c.closing = true
	c.mu.Unlock()
	c.closeStartOnce.Do(func() { close(c.closeStart) })
	<-c.release
	return c.inner.Close()
}

func newMockTrainingSSHServer(t *testing.T, password string, handler mockTrainingSSHHandler) *mockTrainingSSHServer {
	t.Helper()
	hostKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate mock SSH host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatalf("create mock SSH signer: %v", err)
	}
	server := &mockTrainingSSHServer{handler: handler, password: password, done: make(chan struct{})}
	server.config = &ssh.ServerConfig{
		PasswordCallback: func(conn ssh.ConnMetadata, supplied []byte) (*ssh.Permissions, error) {
			if conn.User() != "tester" || string(supplied) != password {
				return nil, errors.New("mock SSH authentication failed")
			}
			return nil, nil
		},
	}
	server.config.AddHostKey(signer)
	server.listener, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for mock SSH server: %v", err)
	}
	go server.acceptLoop()
	t.Cleanup(server.Close)
	return server
}

func (s *mockTrainingSSHServer) address() string {
	return s.listener.Addr().String()
}

func (s *mockTrainingSSHServer) dialer(ctx context.Context, _ string, config *ssh.ClientConfig) (TrainingSSHClient, error) {
	connection, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", s.address())
	if err != nil {
		return nil, err
	}
	clientConnection, channels, requests, err := ssh.NewClientConn(connection, s.address(), config)
	if err != nil {
		_ = connection.Close()
		return nil, err
	}
	return defaultTrainingSSHClient{client: ssh.NewClient(clientConnection, channels, requests)}, nil
}

func (s *mockTrainingSSHServer) acceptLoop() {
	for {
		connection, err := s.listener.Accept()
		if err != nil {
			select {
			case <-s.done:
				return
			default:
			}
			continue
		}
		go s.handleConnection(connection)
	}
}

func (s *mockTrainingSSHServer) handleConnection(connection net.Conn) {
	serverConnection, channels, requests, err := ssh.NewServerConn(connection, s.config)
	if err != nil {
		_ = connection.Close()
		return
	}
	defer serverConnection.Close()
	go ssh.DiscardRequests(requests)
	for newChannel := range channels {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "session channel required")
			continue
		}
		channel, channelRequests, err := newChannel.Accept()
		if err != nil {
			continue
		}
		go s.handleSession(channel, channelRequests)
	}
}

func (s *mockTrainingSSHServer) handleSession(channel ssh.Channel, requests <-chan *ssh.Request) {
	defer channel.Close()
	for request := range requests {
		if request.Type != "exec" {
			_ = request.Reply(false, nil)
			continue
		}
		var payload struct {
			Command string
		}
		if err := ssh.Unmarshal(request.Payload, &payload); err != nil {
			_ = request.Reply(false, nil)
			return
		}
		_ = request.Reply(true, nil)
		input, _ := io.ReadAll(channel)
		s.mu.Lock()
		s.commands = append(s.commands, payload.Command)
		s.mu.Unlock()
		output, commandErr := s.handler(payload.Command, input)
		_, _ = channel.Write([]byte(output))
		status := uint32(0)
		if commandErr != nil {
			status = 1
		}
		_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct {
			Status uint32
		}{Status: status}))
		return
	}
}

func (s *mockTrainingSSHServer) commandList() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

func (s *mockTrainingSSHServer) Close() {
	s.once.Do(func() {
		close(s.done)
		if s.listener != nil {
			_ = s.listener.Close()
		}
	})
}

func newTrainingOnboardingTestService(t *testing.T) (*TrainingService, *pgxpool.Pool, pgtype.UUID) {
	t.Helper()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://multica:multica@localhost:5432/multica?sslmode=disable"
	}
	adminConfig, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		t.Skipf("parse onboarding test database URL: %v", err)
	}
	adminContext, adminCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer adminCancel()
	adminPool, err := pgxpool.NewWithConfig(adminContext, adminConfig)
	if err != nil {
		t.Skipf("open onboarding test database: %v", err)
	}
	if err := adminPool.Ping(adminContext); err != nil {
		adminPool.Close()
		t.Skipf("ping onboarding test database: %v", err)
	}
	schema := fmt.Sprintf("training_onboarding_%d", time.Now().UnixNano())
	if _, err := adminPool.Exec(adminContext, "CREATE SCHEMA "+schema); err != nil {
		adminPool.Close()
		t.Fatalf("create onboarding test schema: %v", err)
	}
	testConfig, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		_, _ = adminPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		adminPool.Close()
		t.Fatalf("parse onboarding schema database URL: %v", err)
	}
	testConfig.ConnConfig.RuntimeParams["search_path"] = schema
	testPool, err := pgxpool.NewWithConfig(adminContext, testConfig)
	if err != nil {
		_, _ = adminPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		adminPool.Close()
		t.Fatalf("open onboarding schema pool: %v", err)
	}
	if err := testPool.Ping(adminContext); err != nil {
		testPool.Close()
		_, _ = adminPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		adminPool.Close()
		t.Fatalf("ping onboarding schema pool: %v", err)
	}
	_, source, _, _ := runtime.Caller(0)
	migrationDirectory := filepath.Join(filepath.Dir(source), "../../migrations")
	for _, statement := range []string{
		"CREATE TABLE workspace (id UUID NOT NULL)",
		readTrainingOnboardingTestMigration(t, filepath.Join(migrationDirectory, "700_training_worker.up.sql")),
		readTrainingOnboardingTestMigration(t, filepath.Join(migrationDirectory, "704_training_job.up.sql")),
		readTrainingOnboardingTestMigration(t, filepath.Join(migrationDirectory, "722_training_artifact_upload.up.sql")),
		readTrainingOnboardingTestMigration(t, filepath.Join(migrationDirectory, "746_training_worker_onboarding.up.sql")),
	} {
		if _, err := testPool.Exec(context.Background(), statement); err != nil {
			testPool.Close()
			_, _ = adminPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
			adminPool.Close()
			t.Fatalf("create onboarding test schema objects: %v", err)
		}
	}
	workspaceID := pgtype.UUID{Bytes: [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}, Valid: true}
	if _, err := testPool.Exec(context.Background(), "INSERT INTO workspace (id) VALUES ($1)", workspaceID); err != nil {
		testPool.Close()
		_, _ = adminPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		adminPool.Close()
		t.Fatalf("insert onboarding test workspace: %v", err)
	}
	service := &TrainingService{
		Queries: db.New(testPool), TxStarter: testPool, Now: time.Now,
		Onboarding: TrainingOnboardingConfig{
			PlatformPublicURL: "http://platform.test",
			WorkerImage:       "worker:test",
			RuntimeImage:      "runtime:test",
			HeartbeatTimeout:  300 * time.Millisecond,
		},
	}
	t.Cleanup(func() {
		stopTrainingOnboardingTestService(service)
		testPool.Close()
		_, _ = adminPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		adminPool.Close()
	})
	return service, testPool, workspaceID
}

func stopTrainingOnboardingTestService(service *TrainingService) {
	service.onboardingMu.Lock()
	stops := make([]context.CancelFunc, 0, len(service.onboardingStops))
	doneChannels := make([]chan struct{}, 0, len(service.onboardingDone))
	for _, stop := range service.onboardingStops {
		stops = append(stops, stop)
	}
	for _, done := range service.onboardingDone {
		doneChannels = append(doneChannels, done)
	}
	service.onboardingMu.Unlock()
	for _, stop := range stops {
		stop()
	}
	for _, done := range doneChannels {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			return
		}
	}

	service.onboardingRevokeFlightsMu.Lock()
	flights := make([]*trainingOnboardingRevokeFlight, 0, len(service.onboardingRevokeFlights))
	for _, flight := range service.onboardingRevokeFlights {
		flight.cancel()
		flights = append(flights, flight)
	}
	service.onboardingRevokeFlightsMu.Unlock()
	for _, flight := range flights {
		select {
		case <-flight.done:
		case <-time.After(10 * time.Second):
			return
		}
	}
}

func readTrainingOnboardingTestMigration(t *testing.T, filename string) string {
	t.Helper()
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatalf("read onboarding test migration %s: %v", filename, err)
	}
	return string(data)
}

func createTrainingSSHOnboarding(t *testing.T, service *TrainingService, workspaceID pgtype.UUID) db.TrainingWorkerOnboarding {
	t.Helper()
	actorID := pgtype.UUID{Bytes: [16]byte{21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36}, Valid: true}
	row, _, err := service.CreateTrainingWorkerOnboarding(context.Background(), workspaceID, actorID, TrainingOnboardingRequest{
		Mode: "ssh", TargetHost: "10.20.30.40", TargetPort: 22, NodeName: "mock-node",
		SSHUser: "tester", SSHPassword: "ssh-password", TrustOnFirstUse: true,
		HostDataDir: "/srv/aimodel/mock", MaxParallelJobs: 1,
	})
	if err != nil {
		t.Fatalf("create SSH onboarding: %v", err)
	}
	return row
}

func waitTrainingOnboardingTerminal(t *testing.T, service *TrainingService, workspaceID, onboardingID pgtype.UUID) db.TrainingWorkerOnboarding {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		row, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: onboardingID})
		if err == nil && (row.State == "succeeded" || row.State == "failed" || row.State == "cancelled") {
			return row
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("onboarding %s did not reach a terminal state", onboardingID)
	return db.TrainingWorkerOnboarding{}
}

func waitTrainingOnboardingRunStopped(t *testing.T, service *TrainingService, onboardingID pgtype.UUID) {
	t.Helper()
	service.onboardingMu.Lock()
	done := service.onboardingDone[onboardingID.String()]
	service.onboardingMu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("onboarding background run %s did not stop", onboardingID)
	}
}

func assertTrainingOnboardingStepsFinished(t *testing.T, row db.TrainingWorkerOnboarding) []TrainingOnboardingStep {
	t.Helper()
	var steps []TrainingOnboardingStep
	if err := json.Unmarshal(row.Steps, &steps); err != nil {
		t.Fatalf("decode onboarding steps: %v", err)
	}
	for _, step := range steps {
		if step.State == "running" || step.State == "pending" {
			t.Errorf("step %q remains %q after cancellation", step.Name, step.State)
		}
		if step.FinishedAt == "" {
			t.Errorf("step %q has no finished_at after cancellation", step.Name)
		}
	}
	return steps
}

func defaultMockTrainingSSHHandler(command string, _ []byte) (string, error) {
	switch {
	case command == "docker info":
		return "docker info", nil
	case strings.HasPrefix(command, "docker info --format"):
		return "{\"nvidia\":{}}", nil
	case strings.HasPrefix(command, "nvidia-smi --query-gpu"):
		return "0, GPU-mock, Mock GPU, 8192, 4096", nil
	case command == "hostname":
		return "mock-host", nil
	case strings.HasPrefix(command, "stat -c"):
		return "123", nil
	case strings.HasPrefix(command, "df -Pk"):
		return "Filesystem 1024-blocks Used Available Capacity Mounted\n/dev/mock 2097152 1 2097151 1% /srv", nil
	case strings.HasPrefix(command, "curl -fsSL"):
		return "ready", nil
	case strings.HasPrefix(command, "docker image inspect"):
		return "", errors.New("image is absent")
	case strings.HasPrefix(command, "docker pull"):
		return "pulled", nil
	case strings.Contains(command, "docker compose") && strings.Contains(command, "logs --tail=50"):
		return "Authorization: Bearer worker-secret\npassword=ssh-password", nil
	default:
		return "", nil
	}
}

func onboardingStepNames(t *testing.T, row db.TrainingWorkerOnboarding) map[string]string {
	t.Helper()
	var steps []TrainingOnboardingStep
	if err := json.Unmarshal(row.Steps, &steps); err != nil {
		t.Fatalf("decode onboarding steps: %v", err)
	}
	result := make(map[string]string, len(steps))
	for _, step := range steps {
		result[step.Name] = step.State
	}
	return result
}

func TestTrainingOnboardingMockSSHAllSixStepsSucceed(t *testing.T) {
	service, pool, workspaceID := newTrainingOnboardingTestService(t)
	var workerStateUpdated sync.Once
	mock := newMockTrainingSSHServer(t, "ssh-password", func(command string, input []byte) (string, error) {
		if strings.Contains(command, "docker compose") && strings.Contains(command, "up -d") {
			workerStateUpdated.Do(func() {
				_, _ = pool.Exec(context.Background(), "UPDATE training_worker SET state='active', last_heartbeat_at=now()")
			})
		}
		return defaultMockTrainingSSHHandler(command, input)
	})
	service.Onboarding.SSHDialer = mock.dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	final := waitTrainingOnboardingTerminal(t, service, workspaceID, row.ID)
	if final.State != "succeeded" {
		t.Fatalf("onboarding state = %s, error=%s: %s", final.State, final.ErrorCode, final.ErrorMessage)
	}
	steps := onboardingStepNames(t, final)
	for _, name := range []string{"preflight", "register", "prepare_host", "prepare_images", "start_worker", "wait_heartbeat"} {
		if steps[name] != "succeeded" {
			t.Fatalf("step %s = %q, all steps=%v", name, steps[name], steps)
		}
	}
	worker, err := service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: final.WorkerID})
	if err != nil {
		t.Fatalf("get registered worker: %v", err)
	}
	if worker.State != "active" {
		t.Fatalf("worker state = %s, want active", worker.State)
	}
}

func TestTrainingOnboardingMockSSHPreflightFailureStopsAtGPU(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	mock := newMockTrainingSSHServer(t, "ssh-password", func(command string, input []byte) (string, error) {
		if strings.HasPrefix(command, "nvidia-smi --query-gpu") {
			return "", nil
		}
		return defaultMockTrainingSSHHandler(command, input)
	})
	service.Onboarding.SSHDialer = mock.dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	final := waitTrainingOnboardingTerminal(t, service, workspaceID, row.ID)
	if final.ErrorCode != "gpu_missing" {
		t.Fatalf("error code = %q, want gpu_missing", final.ErrorCode)
	}
	steps := onboardingStepNames(t, final)
	if steps["preflight"] != "failed" || len(steps) != 1 {
		t.Fatalf("unexpected steps after GPU preflight failure: %v", steps)
	}
	for _, command := range mock.commandList() {
		if command == "hostname" || strings.Contains(command, "mkdir -p") || strings.Contains(command, "docker compose") {
			t.Fatalf("later command ran after GPU preflight failure: %q", command)
		}
	}
}

func TestTrainingOnboardingMockSSHPreflightFailureStopsAtDocker(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	mock := newMockTrainingSSHServer(t, "ssh-password", func(command string, input []byte) (string, error) {
		if command == "docker info" {
			return "", errors.New("docker unavailable")
		}
		return defaultMockTrainingSSHHandler(command, input)
	})
	service.Onboarding.SSHDialer = mock.dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	final := waitTrainingOnboardingTerminal(t, service, workspaceID, row.ID)
	if final.ErrorCode != "docker_unavailable" {
		t.Fatalf("error code = %q, want docker_unavailable", final.ErrorCode)
	}
	steps := onboardingStepNames(t, final)
	if steps["preflight"] != "failed" || len(steps) != 1 {
		t.Fatalf("unexpected steps after Docker preflight failure: %v", steps)
	}
	for _, command := range mock.commandList() {
		if strings.HasPrefix(command, "nvidia-smi") || strings.Contains(command, "mkdir -p") {
			t.Fatalf("later command ran after Docker preflight failure: %q", command)
		}
	}
}

func TestTrainingOnboardingCancelDuringPreflightFinishesStepsAndStopsRun(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	preflightReached := make(chan struct{})
	releasePreflight := make(chan struct{})
	var reachedOnce sync.Once
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(releasePreflight) }) })
	mock := newMockTrainingSSHServer(t, "ssh-password", func(command string, input []byte) (string, error) {
		if command == "docker info" {
			reachedOnce.Do(func() { close(preflightReached) })
			<-releasePreflight
		}
		return defaultMockTrainingSSHHandler(command, input)
	})
	service.Onboarding.SSHDialer = mock.dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	select {
	case <-preflightReached:
	case <-time.After(5 * time.Second):
		t.Fatal("preflight did not start")
	}

	cancelled, err := service.CancelTrainingWorkerOnboarding(context.Background(), workspaceID, row.ID)
	if err != nil {
		t.Fatalf("cancel preflight onboarding: %v", err)
	}
	if cancelled.State != "cancelled" || cancelled.ErrorCode != "cancelled" {
		t.Fatalf("cancel response state/code = %q/%q", cancelled.State, cancelled.ErrorCode)
	}
	releaseOnce.Do(func() { close(releasePreflight) })
	waitTrainingOnboardingRunStopped(t, service, row.ID)

	final, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
	if err != nil {
		t.Fatalf("read preflight-cancelled onboarding: %v", err)
	}
	if final.State != "cancelled" || final.ErrorCode != "cancelled" {
		t.Fatalf("preflight cancellation was overwritten: state=%q code=%q", final.State, final.ErrorCode)
	}
	steps := assertTrainingOnboardingStepsFinished(t, final)
	if len(steps) != 1 || steps[0].Name != "preflight" || steps[0].State != "cancelled" {
		t.Fatalf("preflight cancellation steps = %+v", steps)
	}
}

func TestTrainingOnboardingCancelRevokesWorkerAfterAtomicRegistration(t *testing.T) {
	service, pool, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.CleanupTimeout = time.Second
	registered := make(chan TrainingWorkerCredential, 1)
	persistedWorkerID := make(chan bool, 1)
	releaseRegister := make(chan struct{})
	cancelCommitted := make(chan struct{})
	releaseCancel := make(chan struct{})
	var releaseOnce sync.Once
	var cancelReleaseOnce sync.Once
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseRegister) })
		cancelReleaseOnce.Do(func() { close(releaseCancel) })
	})
	service.onboardingAfterRegister = func(credential TrainingWorkerCredential) {
		var onboardingID pgtype.UUID
		err := pool.QueryRow(context.Background(), "SELECT id FROM training_worker_onboarding WHERE workspace_id = $1 AND worker_id = $2", workspaceID, credential.Worker.ID).Scan(&onboardingID)
		persistedWorkerID <- err == nil && onboardingID.Valid
		registered <- credential
		<-releaseRegister
	}
	service.onboardingAfterCancelCommit = func() {
		close(cancelCommitted)
		<-releaseCancel
	}
	mock := newMockTrainingSSHServer(t, "ssh-password", defaultMockTrainingSSHHandler)
	service.Onboarding.SSHDialer = mock.dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)

	var credential TrainingWorkerCredential
	select {
	case credential = <-registered:
	case <-time.After(5 * time.Second):
		t.Fatal("worker registration did not complete")
	}
	if !credential.Worker.ID.Valid || credential.Token == "" {
		t.Fatal("registration hook received incomplete credentials")
	}
	persisted := <-persistedWorkerID
	service.onboardingMu.Lock()
	done := service.onboardingDone[row.ID.String()]
	service.onboardingMu.Unlock()
	cancelResult := make(chan struct {
		row db.TrainingWorkerOnboarding
		err error
	}, 1)
	go func() {
		cancelled, cancelErr := service.CancelTrainingWorkerOnboarding(context.Background(), workspaceID, row.ID)
		cancelResult <- struct {
			row db.TrainingWorkerOnboarding
			err error
		}{cancelled, cancelErr}
	}()
	select {
	case <-cancelCommitted:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not commit")
	}
	releaseOnce.Do(func() { close(releaseRegister) })
	cancelReleaseOnce.Do(func() { close(releaseCancel) })
	var cancelCompleted struct {
		row db.TrainingWorkerOnboarding
		err error
	}
	select {
	case cancelCompleted = <-cancelResult:
		if cancelCompleted.err != nil {
			t.Fatalf("cancel onboarding during registration handoff: %v", cancelCompleted.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not return after registration handoff")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("onboarding did not finish its cancellation cleanup")
	}
	cancelled := cancelCompleted.row
	if cancelled.State != "cancelled" {
		t.Fatalf("cancel response state = %q, want cancelled", cancelled.State)
	}

	final, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
	if err != nil {
		t.Fatalf("read cancelled onboarding: %v", err)
	}
	if final.State != "cancelled" {
		t.Fatalf("late registration changed onboarding state to %q", final.State)
	}
	assertTrainingOnboardingStepsFinished(t, final)
	worker, err := service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: credential.Worker.ID})
	if err != nil {
		t.Fatalf("read late-registered worker: %v", err)
	}
	if worker.State != "revoked" {
		t.Fatalf("late-registered worker state = %q, want revoked", worker.State)
	}
	if _, err := service.AuthenticateWorker(context.Background(), credential.Worker.ID, credential.Worker.TokenGeneration, credential.Token); !errors.Is(err, ErrTrainingUnauthorized) {
		t.Fatalf("late-registered worker token authenticated after cancellation: %v", err)
	}
	if !persisted {
		t.Error("worker_id was not persisted when registration transaction committed")
	}
}

func TestTrainingOnboardingCancelRetriesTransientRevocationFailureWithoutOverlap(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.HeartbeatTimeout = 10 * time.Second
	service.onboardingRevokePolicy = trainingOnboardingRevokePolicy{
		cancelBudget: 100 * time.Millisecond, retryBudget: 2 * time.Second,
		attemptTimeout: 100 * time.Millisecond, initialBackoff: 10 * time.Millisecond, maximumBackoff: 50 * time.Millisecond,
	}
	credentialChannel := make(chan TrainingWorkerCredential, 1)
	service.onboardingAfterRegister = func(credential TrainingWorkerCredential) { credentialChannel <- credential }
	var attemptMu sync.Mutex
	var firstAttempt time.Time
	var attempts, active, maxActive int
	revokeStarted := make(chan struct{})
	var revokeStartedOnce sync.Once
	service.onboardingRevokeAttempt = func(context.Context, pgtype.UUID, pgtype.UUID) error {
		attemptMu.Lock()
		if firstAttempt.IsZero() {
			firstAttempt = time.Now()
			revokeStartedOnce.Do(func() { close(revokeStarted) })
		}
		attempts++
		active++
		if active > maxActive {
			maxActive = active
		}
		shouldFail := time.Since(firstAttempt) < 250*time.Millisecond
		attemptMu.Unlock()
		time.Sleep(5 * time.Millisecond)
		attemptMu.Lock()
		active--
		attemptMu.Unlock()
		if shouldFail {
			return errors.New("injected transient revoke failure")
		}
		return nil
	}
	mock := newMockTrainingSSHServer(t, "ssh-password", defaultMockTrainingSSHHandler)
	service.Onboarding.SSHDialer = mock.dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	var credential TrainingWorkerCredential
	select {
	case credential = <-credentialChannel:
	case <-time.After(5 * time.Second):
		t.Fatal("worker registration did not complete")
	}
	if _, err := service.CancelTrainingWorkerOnboarding(context.Background(), workspaceID, row.ID); err != nil {
		t.Fatalf("cancel onboarding during transient revoke failures: %v", err)
	}
	select {
	case <-revokeStarted:
	case <-time.After(time.Second):
		t.Fatal("worker revocation was not attempted")
	}
	deadline := time.Now().Add(3 * time.Second)
	var worker db.TrainingWorker
	var readErr error
	for time.Now().Before(deadline) {
		worker, readErr = service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: credential.Worker.ID})
		if readErr == nil && worker.State == "revoked" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if readErr != nil {
		t.Fatalf("read retried worker: %v", readErr)
	}
	if worker.State != "revoked" {
		t.Fatalf("worker state after retry recovery = %q, want revoked", worker.State)
	}
	if _, err := service.AuthenticateWorker(context.Background(), credential.Worker.ID, credential.Worker.TokenGeneration, credential.Token); !errors.Is(err, ErrTrainingUnauthorized) {
		t.Fatalf("worker token authenticated after retry recovery: %v", err)
	}
	attemptMu.Lock()
	gotAttempts, gotMaxActive := attempts, maxActive
	attemptMu.Unlock()
	if gotAttempts < 2 {
		t.Fatalf("revocation attempts = %d, want retries after transient failures", gotAttempts)
	}
	if gotMaxActive != 1 {
		t.Fatalf("concurrent revocation attempts = %d, want serialized maximum 1", gotMaxActive)
	}
}

func TestTrainingOnboardingCancelPersistsPendingRevocationAfterRetryBudget(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.HeartbeatTimeout = 10 * time.Second
	service.onboardingRevokePolicy = trainingOnboardingRevokePolicy{
		cancelBudget: 50 * time.Millisecond, retryBudget: 100 * time.Millisecond,
		attemptTimeout: 50 * time.Millisecond, initialBackoff: 5 * time.Millisecond, maximumBackoff: 10 * time.Millisecond,
	}
	credentialChannel := make(chan TrainingWorkerCredential, 1)
	service.onboardingAfterRegister = func(credential TrainingWorkerCredential) { credentialChannel <- credential }
	service.onboardingRevokeAttempt = func(context.Context, pgtype.UUID, pgtype.UUID) error {
		return errors.New("injected persistent revoke failure")
	}
	mock := newMockTrainingSSHServer(t, "ssh-password", defaultMockTrainingSSHHandler)
	service.Onboarding.SSHDialer = mock.dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	select {
	case <-credentialChannel:
	case <-time.After(5 * time.Second):
		t.Fatal("worker registration did not complete")
	}
	if _, err := service.CancelTrainingWorkerOnboarding(context.Background(), workspaceID, row.ID); err != nil {
		t.Fatalf("cancel onboarding during persistent revoke failures: %v", err)
	}
	waitTrainingOnboardingRunStopped(t, service, row.ID)
	final, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
	if err != nil {
		t.Fatalf("read pending-revocation onboarding: %v", err)
	}
	if final.State != "cancelled" || final.ErrorCode != "cancelled" || final.ErrorMessage != "token_revoke_pending" {
		t.Fatalf("pending-revocation status = state %q, code %q, message %q", final.State, final.ErrorCode, final.ErrorMessage)
	}
}

func TestTrainingOnboardingCancelPendingRevocationSurvivesCrashBeforeRevoke(t *testing.T) {
	service, pool, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.HeartbeatTimeout = 10 * time.Second
	service.onboardingRevokePolicy = trainingOnboardingRevokePolicy{
		cancelBudget: 50 * time.Millisecond, retryBudget: 2 * time.Second,
		attemptTimeout: 500 * time.Millisecond, initialBackoff: 5 * time.Millisecond, maximumBackoff: 20 * time.Millisecond,
	}
	credentials := make(chan TrainingWorkerCredential, 1)
	service.onboardingAfterRegister = func(credential TrainingWorkerCredential) { credentials <- credential }
	service.onboardingRevokeAttempt = func(context.Context, pgtype.UUID, pgtype.UUID) error {
		return errors.New("injected revoke interruption before process restart")
	}
	service.Onboarding.SSHDialer = newMockTrainingSSHServer(t, "ssh-password", defaultMockTrainingSSHHandler).dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	var credential TrainingWorkerCredential
	select {
	case credential = <-credentials:
	case <-time.After(5 * time.Second):
		t.Fatal("worker registration did not complete")
	}
	cancelCommitted := make(chan struct{})
	releaseCancel := make(chan struct{})
	var releaseCancelOnce sync.Once
	service.onboardingAfterCancelCommit = func() {
		close(cancelCommitted)
		<-releaseCancel
	}
	t.Cleanup(func() { releaseCancelOnce.Do(func() { close(releaseCancel) }) })
	cancelDone := make(chan error, 1)
	go func() {
		_, cancelErr := service.CancelTrainingWorkerOnboarding(context.Background(), workspaceID, row.ID)
		cancelDone <- cancelErr
	}()
	select {
	case <-cancelCommitted:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel transaction did not pause after commit")
	}
	committed, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
	if err != nil {
		t.Fatalf("read onboarding immediately after cancel commit: %v", err)
	}
	if committed.State != "cancelled" || committed.ErrorCode != "cancelled" || committed.ErrorMessage != "token_revoke_pending" {
		t.Fatalf("committed cancel row = state %q code %q message %q, want cancelled/cancelled/token_revoke_pending", committed.State, committed.ErrorCode, committed.ErrorMessage)
	}
	worker, err := service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: credential.Worker.ID})
	if err != nil {
		t.Fatalf("read worker before recovery: %v", err)
	}
	if worker.State == "revoked" {
		t.Fatal("worker was revoked before the recovery pass")
	}
	if _, err := service.AuthenticateWorker(context.Background(), credential.Worker.ID, credential.Worker.TokenGeneration, credential.Token); err != nil {
		t.Fatalf("token should still be valid before recovery: %v", err)
	}
	if _, err := pool.Exec(context.Background(), "UPDATE training_worker_onboarding SET updated_at = now() - interval '2 minutes' WHERE workspace_id = $1 AND id = $2", workspaceID, row.ID); err != nil {
		t.Fatalf("age pending revocation lease: %v", err)
	}
	service.onboardingRevokeAttempt = nil
	reconciled, err := service.reconcileTrainingOnboardingPendingRevocations(context.Background())
	if err != nil {
		t.Fatalf("reconcile crash-left pending revocation: %v", err)
	}
	if reconciled != 1 {
		t.Fatalf("reconciled rows = %d, want 1", reconciled)
	}
	final, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
	if err != nil {
		t.Fatalf("read recovered onboarding: %v", err)
	}
	if final.State != "cancelled" || final.ErrorCode != "cancelled" || final.ErrorMessage != "" {
		t.Fatalf("recovered onboarding = state %q code %q message %q", final.State, final.ErrorCode, final.ErrorMessage)
	}
	worker, err = service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: credential.Worker.ID})
	if err != nil {
		t.Fatalf("read worker after recovery: %v", err)
	}
	if worker.State != "revoked" {
		t.Fatalf("worker state after recovery = %q, want revoked", worker.State)
	}
	if _, err := service.AuthenticateWorker(context.Background(), credential.Worker.ID, credential.Worker.TokenGeneration, credential.Token); !errors.Is(err, ErrTrainingUnauthorized) {
		t.Fatalf("old worker token authenticated after recovery: %v", err)
	}
	releaseCancelOnce.Do(func() { close(releaseCancel) })
	select {
	case cancelErr := <-cancelDone:
		if cancelErr != nil {
			t.Fatalf("finish canceled request after recovery completed: %v", cancelErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel request did not finish after recovery")
	}
	waitTrainingOnboardingRunStopped(t, service, row.ID)
}

func TestTrainingOnboardingCancelJoinsBackgroundRevocationAndReconcilesPending(t *testing.T) {
	service, pool, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.HeartbeatTimeout = 10 * time.Second
	service.onboardingRevokePolicy = trainingOnboardingRevokePolicy{
		cancelBudget: 120 * time.Millisecond, retryBudget: 2 * time.Second,
		attemptTimeout: 500 * time.Millisecond, initialBackoff: 10 * time.Millisecond, maximumBackoff: 30 * time.Millisecond,
	}
	credentials := make(chan TrainingWorkerCredential, 1)
	service.onboardingAfterRegister = func(credential TrainingWorkerCredential) { credentials <- credential }
	var attemptMu sync.Mutex
	var attempts, active, maxActive int
	attemptStarted := make(chan struct{})
	var startedOnce sync.Once
	failRevocation := true
	service.onboardingRevokeAttempt = func(context.Context, pgtype.UUID, pgtype.UUID) error {
		attemptMu.Lock()
		attempts++
		active++
		if active > maxActive {
			maxActive = active
		}
		fail := failRevocation
		attemptMu.Unlock()
		startedOnce.Do(func() { close(attemptStarted) })
		time.Sleep(2 * time.Millisecond)
		attemptMu.Lock()
		active--
		attemptMu.Unlock()
		if fail {
			return errors.New("injected persistent revoke failure")
		}
		return nil
	}
	service.Onboarding.SSHDialer = newMockTrainingSSHServer(t, "ssh-password", defaultMockTrainingSSHHandler).dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	var credential TrainingWorkerCredential
	select {
	case credential = <-credentials:
	case <-time.After(5 * time.Second):
		t.Fatal("worker registration did not complete")
	}

	backgroundDone := make(chan error, 1)
	go func() {
		backgroundDone <- service.retryTrainingOnboardingWorkerRevocation(workspaceID, row.ID, credential.Worker.ID)
	}()
	select {
	case <-attemptStarted:
	case <-time.After(time.Second):
		t.Fatal("background revocation did not start")
	}

	type cancelResult struct {
		row     db.TrainingWorkerOnboarding
		err     error
		elapsed time.Duration
	}
	const concurrentCancels = 6
	cancelResults := make(chan cancelResult, concurrentCancels)
	for range concurrentCancels {
		go func() {
			started := time.Now()
			cancelled, cancelErr := service.CancelTrainingWorkerOnboarding(context.Background(), workspaceID, row.ID)
			cancelResults <- cancelResult{row: cancelled, err: cancelErr, elapsed: time.Since(started)}
		}()
	}
	for range concurrentCancels {
		result := <-cancelResults
		if result.err != nil {
			t.Fatalf("cancel onboarding while background revocation is running: %v", result.err)
		}
		cancelBudget := service.trainingOnboardingRevokePolicy().cancelBudget
		if result.elapsed > cancelBudget+500*time.Millisecond {
			t.Fatalf("cancel waited %s behind the background retry loop, want <= %s", result.elapsed, cancelBudget+500*time.Millisecond)
		}
		if result.row.State != "cancelled" || result.row.ErrorCode != "cancelled" || result.row.ErrorMessage != "token_revoke_pending" {
			t.Fatalf("cancel response = state %q code %q message %q, want cancelled/cancelled/token_revoke_pending", result.row.State, result.row.ErrorCode, result.row.ErrorMessage)
		}
	}
	if _, err := pool.Exec(context.Background(), "UPDATE training_worker_onboarding SET updated_at = now() - interval '2 minutes' WHERE workspace_id = $1 AND id = $2", workspaceID, row.ID); err != nil {
		t.Fatalf("age pending-revocation lease for concurrent reconcile: %v", err)
	}
	claimed, err := service.Queries.ClaimNextPendingTrainingWorkerOnboardingRevocation(context.Background())
	if err != nil {
		t.Fatalf("claim aged pending-revocation row: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != row.ID {
		t.Fatalf("claimed pending-revocation rows = %v, want only onboarding %s", claimed, row.ID)
	}
	claimedAgain, err := service.Queries.ClaimNextPendingTrainingWorkerOnboardingRevocation(context.Background())
	if err != nil {
		t.Fatalf("repeat pending-revocation claim: %v", err)
	}
	if len(claimedAgain) != 0 {
		t.Fatalf("second claim returned %d rows while the first claim lease is fresh", len(claimedAgain))
	}
	if _, err := pool.Exec(context.Background(), "UPDATE training_worker_onboarding SET updated_at = now() - interval '2 minutes' WHERE workspace_id = $1 AND id = $2", workspaceID, row.ID); err != nil {
		t.Fatalf("age pending-revocation lease for active-flight reconcile: %v", err)
	}
	concurrentReconcileDone := make(chan error, 1)
	go func() {
		_, reconcileErr := service.reconcileTrainingOnboardingPendingRevocations(context.Background())
		concurrentReconcileDone <- reconcileErr
	}()
	select {
	case <-backgroundDone:
	case <-time.After(3 * time.Second):
		t.Fatal("scaled background retry did not finish")
	}
	select {
	case reconcileErr := <-concurrentReconcileDone:
		if reconcileErr != nil {
			t.Fatalf("reconcile while background revocation was running: %v", reconcileErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("concurrent reconcile did not return")
	}
	waitTrainingOnboardingRunStopped(t, service, row.ID)

	attemptMu.Lock()
	failRevocation = false
	gotMaxActive := maxActive
	attemptMu.Unlock()
	if gotMaxActive != 1 {
		t.Fatalf("concurrent revoke attempts = %d, want at most one", gotMaxActive)
	}
	if _, err := pool.Exec(context.Background(), "UPDATE training_worker_onboarding SET updated_at = now() - interval '2 minutes' WHERE workspace_id = $1 AND id = $2", workspaceID, row.ID); err != nil {
		t.Fatalf("age pending-revocation lease for recovery reconcile: %v", err)
	}
	reconciled, err := service.reconcileTrainingOnboardingPendingRevocations(context.Background())
	if err != nil {
		t.Fatalf("reconcile pending worker revocation: %v", err)
	}
	if reconciled != 1 {
		t.Fatalf("reconciled pending revocations = %d, want 1", reconciled)
	}
	final, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
	if err != nil {
		t.Fatalf("read reconciled onboarding: %v", err)
	}
	if final.State != "cancelled" || final.ErrorCode != "cancelled" || final.ErrorMessage != "" {
		t.Fatalf("reconciled onboarding = state %q code %q message %q", final.State, final.ErrorCode, final.ErrorMessage)
	}
	worker, err := service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: credential.Worker.ID})
	if err != nil {
		t.Fatalf("read reconciled worker: %v", err)
	}
	if worker.State != "revoked" {
		t.Fatalf("worker state after reconciliation = %q, want revoked", worker.State)
	}
	if _, err := service.AuthenticateWorker(context.Background(), credential.Worker.ID, credential.Worker.TokenGeneration, credential.Token); !errors.Is(err, ErrTrainingUnauthorized) {
		t.Fatalf("worker token authenticated after reconciliation: %v", err)
	}
	service.onboardingRevokeFlightsMu.Lock()
	flightCount := len(service.onboardingRevokeFlights)
	service.onboardingRevokeFlightsMu.Unlock()
	if flightCount != 0 {
		t.Fatalf("revocation flight map retained %d entries", flightCount)
	}
	attemptMu.Lock()
	defer attemptMu.Unlock()
	if attempts < 1 {
		t.Fatal("background revocation attempt was not observed")
	}
}

func TestTrainingOnboardingReconcileClaimsRowsIndividuallyAndDoesNotBlockLeaseTicker(t *testing.T) {
	service, pool, workspaceID := newTrainingOnboardingTestService(t)
	actorID := pgtype.UUID{Bytes: [16]byte{81, 82, 83, 84, 85, 86, 87, 88, 89, 90, 91, 92, 93, 94, 95, 96}, Valid: true}
	registerWorker := func(nodeName string) TrainingWorkerCredential {
		credential, err := service.RegisterWorker(context.Background(), workspaceID, actorID, TrainingWorkerRegistration{
			NodeName: nodeName, Hostname: nodeName + ".test", Labels: map[string]string{}, WorkerVersion: "test", MaxParallelJobs: 1,
		})
		if err != nil {
			t.Fatalf("register worker %s: %v", nodeName, err)
		}
		if _, err := pool.Exec(context.Background(), "UPDATE training_worker SET state = 'active', registered_at = now() - interval '2 minutes', last_heartbeat_at = NULL WHERE workspace_id = $1 AND id = $2", workspaceID, credential.Worker.ID); err != nil {
			t.Fatalf("age worker %s: %v", nodeName, err)
		}
		return credential
	}
	firstWorker := registerWorker("reconcile-first")
	secondWorker := registerWorker("reconcile-second")
	createPending := func(workerID pgtype.UUID, nodeName string) db.TrainingWorkerOnboarding {
		row, _, err := service.CreateTrainingWorkerOnboarding(context.Background(), workspaceID, actorID, TrainingOnboardingRequest{
			Mode: "command", NodeName: nodeName, MaxParallelJobs: 1,
		})
		if err != nil {
			t.Fatalf("create command onboarding %s: %v", nodeName, err)
		}
		if _, err := pool.Exec(context.Background(), "UPDATE training_worker_onboarding SET worker_id = $1, state = 'cancelled', error_code = 'cancelled', error_message = 'token_revoke_pending', finished_at = now(), updated_at = now() - interval '2 minutes' WHERE workspace_id = $2 AND id = $3", workerID, workspaceID, row.ID); err != nil {
			t.Fatalf("seed pending revocation for %s: %v", nodeName, err)
		}
		return row
	}
	firstRow := createPending(firstWorker.Worker.ID, "reconcile-first")
	secondRow := createPending(secondWorker.Worker.ID, "reconcile-second")
	service.onboardingRevokePolicy = trainingOnboardingRevokePolicy{
		cancelBudget: 20 * time.Millisecond, retryBudget: 250 * time.Millisecond,
		attemptTimeout: 100 * time.Millisecond, initialBackoff: 5 * time.Millisecond, maximumBackoff: 10 * time.Millisecond,
	}
	firstAttempt := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondAttempt := make(chan struct{})
	var firstOnce, secondOnce sync.Once
	service.onboardingRevokeAttempt = func(ctx context.Context, _ pgtype.UUID, workerID pgtype.UUID) error {
		if workerID == firstWorker.Worker.ID {
			firstOnce.Do(func() {
				close(firstAttempt)
				select {
				case <-releaseFirst:
				case <-ctx.Done():
				}
			})
		} else if workerID == secondWorker.Worker.ID {
			secondOnce.Do(func() { close(secondAttempt) })
		}
		return errors.New("injected pending revoke failure")
	}

	maintenanceContext, cancelMaintenance := context.WithCancel(context.Background())
	maintenanceDone := service.startTrainingServiceMaintenance(maintenanceContext, 20*time.Millisecond, 10*time.Millisecond)
	select {
	case <-firstAttempt:
	case <-time.After(time.Second):
		cancelMaintenance()
		<-maintenanceDone
		t.Fatal("first pending revocation did not start")
	}
	time.Sleep(35 * time.Millisecond)
	firstClaim, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: firstRow.ID})
	if err != nil {
		t.Fatalf("read first claimed row: %v", err)
	}
	secondClaim, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: secondRow.ID})
	if err != nil {
		t.Fatalf("read unclaimed row: %v", err)
	}
	if time.Since(firstClaim.UpdatedAt.Time) > 10*time.Second {
		t.Fatalf("first row claim did not refresh its lease: %s", firstClaim.UpdatedAt.Time)
	}
	if time.Since(secondClaim.UpdatedAt.Time) < time.Minute {
		t.Fatalf("second row lease was refreshed before processing began: %s", secondClaim.UpdatedAt.Time)
	}
	for _, worker := range []TrainingWorkerCredential{firstWorker, secondWorker} {
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			current, getErr := service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: worker.Worker.ID})
			if getErr == nil && current.State == "offline" {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		current, getErr := service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: worker.Worker.ID})
		if getErr != nil || current.State != "offline" {
			t.Fatalf("lease ticker did not reclaim worker %s while revoke was blocked, state %q, error %v", worker.Worker.ID, current.State, getErr)
		}
	}
	close(releaseFirst)
	select {
	case <-secondAttempt:
	case <-time.After(2 * time.Second):
		cancelMaintenance()
		<-maintenanceDone
		t.Fatal("second pending revocation did not start after the first row budget")
	}
	secondClaim, err = service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: secondRow.ID})
	if err != nil {
		t.Fatalf("read second claimed row: %v", err)
	}
	if gap := secondClaim.UpdatedAt.Time.Sub(firstClaim.UpdatedAt.Time); gap < 100*time.Millisecond {
		t.Fatalf("row lease starts were only %s apart, want per-row claim after the first bounded attempt", gap)
	}
	cancelMaintenance()
	select {
	case <-maintenanceDone:
	case <-time.After(2 * time.Second):
		t.Fatal("maintenance goroutines did not stop after context cancellation")
	}
}

func TestTrainingOnboardingCancelDefaultRevokeBudgetBoundsElapsedTime(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.HeartbeatTimeout = 10 * time.Second
	if policy := service.trainingOnboardingRevokePolicy(); policy.cancelBudget != 8*time.Second || policy.retryBudget != 45*time.Second {
		t.Fatalf("default revoke policy = cancel %s retry %s, want 8s/45s", policy.cancelBudget, policy.retryBudget)
	}
	credentials := make(chan TrainingWorkerCredential, 1)
	service.onboardingAfterRegister = func(credential TrainingWorkerCredential) { credentials <- credential }
	service.onboardingRevokeAttempt = func(context.Context, pgtype.UUID, pgtype.UUID) error {
		return errors.New("injected persistent revoke failure")
	}
	service.Onboarding.SSHDialer = newMockTrainingSSHServer(t, "ssh-password", defaultMockTrainingSSHHandler).dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	select {
	case <-credentials:
	case <-time.After(5 * time.Second):
		t.Fatal("worker registration did not complete")
	}
	started := time.Now()
	cancelled, err := service.CancelTrainingWorkerOnboarding(context.Background(), workspaceID, row.ID)
	if err != nil {
		t.Fatalf("cancel onboarding with default revoke budget: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("cancel took %s with the default 8s budget, want <= 10s", elapsed)
	}
	if cancelled.ErrorMessage != "token_revoke_pending" {
		t.Fatalf("cancel response error_message = %q, want token_revoke_pending", cancelled.ErrorMessage)
	}
	waitTrainingOnboardingRunStopped(t, service, row.ID)
	service.onboardingRevokeFlightsMu.Lock()
	flight := service.onboardingRevokeFlights[row.ID.String()]
	if flight != nil {
		flight.cancel()
	}
	service.onboardingRevokeFlightsMu.Unlock()
	if flight != nil {
		select {
		case <-flight.done:
		case <-time.After(time.Second):
			t.Fatal("test cleanup could not stop the remaining retry flight")
		}
	}
}

func TestTrainingOnboardingCancelAfterFinalStatusReadClosesRunAndRevokesWorker(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.CleanupTimeout = 500 * time.Millisecond
	finalStatusRead := make(chan struct{})
	releaseDefer := make(chan struct{})
	cancelCommitted := make(chan struct{})
	releaseCancel := make(chan struct{})
	closeStarted := make(chan struct{})
	releaseClose := make(chan struct{})
	var releaseDeferOnce sync.Once
	var releaseCancelOnce sync.Once
	var releaseCloseOnce sync.Once
	var reachedOnce sync.Once
	service.onboardingAfterCleanupStatusRead = func(current db.TrainingWorkerOnboarding) {
		if current.State != "running" {
			t.Errorf("final deferred state read = %q, want running", current.State)
		}
		reachedOnce.Do(func() { close(finalStatusRead) })
		<-releaseDefer
	}
	service.onboardingAfterCancelCommit = func() {
		close(cancelCommitted)
		<-releaseCancel
	}
	t.Cleanup(func() {
		releaseDeferOnce.Do(func() { close(releaseDefer) })
		releaseCancelOnce.Do(func() { close(releaseCancel) })
		releaseCloseOnce.Do(func() { close(releaseClose) })
	})
	credentials := make(chan TrainingWorkerCredential, 1)
	service.onboardingAfterRegister = func(credential TrainingWorkerCredential) { credentials <- credential }
	mock := newMockTrainingSSHServer(t, "ssh-password", func(command string, input []byte) (string, error) {
		if strings.HasPrefix(command, "mkdir -p") {
			return "", errors.New("injected remote prepare failure")
		}
		return defaultMockTrainingSSHHandler(command, input)
	})
	service.Onboarding.SSHDialer = func(ctx context.Context, address string, config *ssh.ClientConfig) (TrainingSSHClient, error) {
		client, err := mock.dialer(ctx, address, config)
		if err != nil {
			return nil, err
		}
		return &closeBlockingTrainingSSHClient{inner: client, closeStart: closeStarted, release: releaseClose}, nil
	}
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	var credential TrainingWorkerCredential
	select {
	case credential = <-credentials:
	case <-time.After(5 * time.Second):
		t.Fatal("worker registration did not complete")
	}
	select {
	case <-finalStatusRead:
	case <-time.After(5 * time.Second):
		t.Fatal("background defer did not pause after its final running-state read")
	}

	cancelDone := make(chan struct {
		row db.TrainingWorkerOnboarding
		err error
	}, 1)
	go func() {
		cancelled, cancelErr := service.CancelTrainingWorkerOnboarding(context.Background(), workspaceID, row.ID)
		cancelDone <- struct {
			row db.TrainingWorkerOnboarding
			err error
		}{row: cancelled, err: cancelErr}
	}()
	select {
	case <-cancelCommitted:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel transaction did not commit while defer was paused")
	}
	releaseDeferOnce.Do(func() { close(releaseDefer) })
	closedBeforeCancelHookReleased := false
	select {
	case <-closeStarted:
		closedBeforeCancelHookReleased = true
	case <-time.After(150 * time.Millisecond):
	}
	releaseCloseOnce.Do(func() { close(releaseClose) })
	releaseCancelOnce.Do(func() { close(releaseCancel) })
	var cancelResult struct {
		row db.TrainingWorkerOnboarding
		err error
	}
	select {
	case cancelResult = <-cancelDone:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not finish after its post-commit pause was released")
	}
	cancelled, err := cancelResult.row, cancelResult.err
	if err != nil {
		t.Fatalf("cancel onboarding during deferred cleanup decision: %v", err)
	}
	if cancelled.State != "cancelled" {
		t.Fatalf("cancel response state = %q, want cancelled", cancelled.State)
	}
	if cancelled.ErrorMessage != "" {
		t.Fatalf("successful cancel response error_message = %q, want empty after revocation", cancelled.ErrorMessage)
	}
	waitTrainingOnboardingRunStopped(t, service, row.ID)
	if !closedBeforeCancelHookReleased {
		t.Error("remote SSH client was not closed after the run's final status read")
	}
	commands := strings.Join(mock.commandList(), "\n")
	if strings.Contains(commands, "down --remove-orphans") || strings.Contains(commands, "rm -f --") {
		t.Fatalf("remote cleanup used a run that had already closed: %s", commands)
	}
	worker, err := service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: credential.Worker.ID})
	if err != nil {
		t.Fatalf("read cancelled worker: %v", err)
	}
	if worker.State != "revoked" {
		t.Fatalf("worker state after cancel = %q, want revoked", worker.State)
	}
	if _, err := service.AuthenticateWorker(context.Background(), credential.Worker.ID, credential.Worker.TokenGeneration, credential.Token); !errors.Is(err, ErrTrainingUnauthorized) {
		t.Fatalf("worker token authenticated after cancel: %v", err)
	}
}

func TestTrainingOnboardingPreflightFailurePreservesContextCancellation(t *testing.T) {
	err := trainingOnboardingPreflightFailure("docker info", context.Canceled)
	if !errors.Is(err, ErrTrainingOnboardingPreflight) || !errors.Is(err, context.Canceled) {
		t.Fatalf("preflight cancellation error lost a cause: %v", err)
	}
}

func TestTrainingOnboardingMockSSHAuthenticationFailureDoesNotRegisterWorker(t *testing.T) {
	service, pool, workspaceID := newTrainingOnboardingTestService(t)
	mock := newMockTrainingSSHServer(t, "correct-password", defaultMockTrainingSSHHandler)
	service.Onboarding.SSHDialer = mock.dialer
	actorID := pgtype.UUID{Bytes: [16]byte{41, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, 56}, Valid: true}
	row, _, err := service.CreateTrainingWorkerOnboarding(context.Background(), workspaceID, actorID, TrainingOnboardingRequest{
		Mode: "ssh", TargetHost: "10.20.30.40", TargetPort: 22, NodeName: "auth-failure",
		SSHUser: "tester", SSHPassword: "wrong-password", TrustOnFirstUse: true,
	})
	if err != nil {
		t.Fatalf("create authentication failure onboarding: %v", err)
	}
	final := waitTrainingOnboardingTerminal(t, service, workspaceID, row.ID)
	if final.ErrorCode != "ssh_authentication_failed" {
		t.Fatalf("error code = %q, want ssh_authentication_failed", final.ErrorCode)
	}
	var workers int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM training_worker").Scan(&workers); err != nil {
		t.Fatalf("count registered workers: %v", err)
	}
	if workers != 0 {
		t.Fatalf("authentication failure registered %d worker(s)", workers)
	}
}

func TestTrainingOnboardingMockSSHPlatformUnreachableStopsBeforeRegister(t *testing.T) {
	service, pool, workspaceID := newTrainingOnboardingTestService(t)
	mock := newMockTrainingSSHServer(t, "ssh-password", func(command string, input []byte) (string, error) {
		if strings.HasPrefix(command, "curl -fsSL") {
			return "", errors.New("platform is unreachable")
		}
		return defaultMockTrainingSSHHandler(command, input)
	})
	service.Onboarding.SSHDialer = mock.dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	final := waitTrainingOnboardingTerminal(t, service, workspaceID, row.ID)
	if final.ErrorCode != "platform_unreachable" {
		t.Fatalf("error code = %q, want platform_unreachable", final.ErrorCode)
	}
	var workers int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM training_worker").Scan(&workers); err != nil {
		t.Fatalf("count registered workers: %v", err)
	}
	if workers != 0 {
		t.Fatalf("platform preflight registered %d worker(s)", workers)
	}
}

func TestTrainingOnboardingMockSSHHeartbeatTimeoutPersistsRedactedLogs(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.HeartbeatTimeout = 80 * time.Millisecond
	mock := newMockTrainingSSHServer(t, "ssh-password", defaultMockTrainingSSHHandler)
	service.Onboarding.SSHDialer = mock.dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	final := waitTrainingOnboardingTerminal(t, service, workspaceID, row.ID)
	if final.ErrorCode != "heartbeat_timeout" {
		t.Fatalf("error code = %q, want heartbeat_timeout", final.ErrorCode)
	}
	if strings.Contains(final.ContainerLogsTail, "worker-secret") || strings.Contains(final.ContainerLogsTail, "ssh-password") {
		t.Fatalf("heartbeat logs contain a secret: %q", final.ContainerLogsTail)
	}
	if !strings.Contains(final.ContainerLogsTail, "[redacted]") {
		t.Fatalf("heartbeat logs were not redacted: %q", final.ContainerLogsTail)
	}
	if !strings.Contains(final.ContainerLogsTail, "Authorization: [redacted]") {
		t.Fatalf("authorization header was not redacted: %q", final.ContainerLogsTail)
	}
}

func TestTrainingOnboardingCredentialsAreNeverPersistedAndByteSlicesClear(t *testing.T) {
	service, pool, workspaceID := newTrainingOnboardingTestService(t)
	mock := newMockTrainingSSHServer(t, "clear-me-password", func(command string, input []byte) (string, error) {
		if strings.Contains(command, "docker compose") && strings.Contains(command, "up -d") {
			_, _ = pool.Exec(context.Background(), "UPDATE training_worker SET state='active', last_heartbeat_at=now()")
		}
		return defaultMockTrainingSSHHandler(command, input)
	})
	service.Onboarding.SSHDialer = mock.dialer
	secretPassword := "clear-me-password"
	secretPrivateKey := "clear-me-private-key"
	secretPassphrase := "clear-me-passphrase"
	type clearObservation struct {
		length int
		zeroed bool
	}
	var observationsMu sync.Mutex
	observations := make([]clearObservation, 0, 8)
	trainingOnboardingClearObserverMu.Lock()
	trainingOnboardingClearObserver = func(value []byte) {
		zeroed := true
		for _, byteValue := range value {
			if byteValue != 0 {
				zeroed = false
				break
			}
		}
		observationsMu.Lock()
		observations = append(observations, clearObservation{length: len(value), zeroed: zeroed})
		observationsMu.Unlock()
	}
	trainingOnboardingClearObserverMu.Unlock()
	defer func() {
		trainingOnboardingClearObserverMu.Lock()
		trainingOnboardingClearObserver = nil
		trainingOnboardingClearObserverMu.Unlock()
	}()
	actorID := pgtype.UUID{Bytes: [16]byte{61, 62, 63, 64, 65, 66, 67, 68, 69, 70, 71, 72, 73, 74, 75, 76}, Valid: true}
	row, _, err := service.CreateTrainingWorkerOnboarding(context.Background(), workspaceID, actorID, TrainingOnboardingRequest{
		Mode: "ssh", TargetHost: "10.20.30.40", TargetPort: 22, NodeName: "secret-check",
		SSHUser: "tester", SSHPassword: secretPassword, TrustOnFirstUse: true,
	})
	if err != nil {
		t.Fatalf("create credential zeroing onboarding: %v", err)
	}
	final := waitTrainingOnboardingTerminal(t, service, workspaceID, row.ID)
	if final.State != "succeeded" {
		t.Fatalf("password onboarding did not succeed: state=%s code=%s message=%s", final.State, final.ErrorCode, final.ErrorMessage)
	}
	serialized, err := json.Marshal(final)
	if err != nil {
		t.Fatalf("marshal onboarding row: %v", err)
	}
	for _, secret := range []string{secretPassword, secretPrivateKey, secretPassphrase, "worker-secret"} {
		if strings.Contains(string(serialized), secret) {
			t.Fatalf("onboarding row persisted secret %q: %s", secret, serialized)
		}
	}
	privateRow, _, err := service.CreateTrainingWorkerOnboarding(context.Background(), workspaceID, actorID, TrainingOnboardingRequest{
		Mode: "ssh", TargetHost: "10.20.30.40", TargetPort: 22, NodeName: "private-key-secret-check",
		SSHUser: "tester", SSHPrivateKey: secretPrivateKey, SSHPrivateKeyPassphrase: secretPassphrase, TrustOnFirstUse: true,
	})
	if err != nil {
		t.Fatalf("create private key credential onboarding: %v", err)
	}
	privateFinal := waitTrainingOnboardingTerminal(t, service, workspaceID, privateRow.ID)
	privateSerialized, err := json.Marshal(privateFinal)
	if err != nil {
		t.Fatalf("marshal private key onboarding row: %v", err)
	}
	for _, secret := range []string{secretPassword, secretPrivateKey, secretPassphrase, "worker-secret"} {
		if strings.Contains(string(privateSerialized), secret) {
			t.Fatalf("private-key onboarding row persisted secret %q: %s", secret, privateSerialized)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		observationsMu.Lock()
		count := len(observations)
		observationsMu.Unlock()
		if count >= 7 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	observationsMu.Lock()
	defer observationsMu.Unlock()
	if len(observations) < 7 {
		t.Fatalf("production clearTrainingBytes observer saw %d calls, want at least 7", len(observations))
	}
	for index, observation := range observations {
		if !observation.zeroed {
			t.Fatalf("production credential buffer %d was not zeroed, length=%d", index, observation.length)
		}
	}
	seenSecretLengths := map[int]bool{}
	for _, observation := range observations {
		seenSecretLengths[observation.length] = true
	}
	if !seenSecretLengths[len([]byte(secretPassword))] || !seenSecretLengths[len([]byte(secretPrivateKey))] || !seenSecretLengths[len([]byte(secretPassphrase))] || !seenSecretLengths[64] {
		t.Fatalf("observer did not see password, private key, passphrase and worker token lengths: %v", observations)
	}
}

func TestTrainingOnboardingSSRFTargetsRejectedBeforeDial(t *testing.T) {
	service := &TrainingService{Onboarding: TrainingOnboardingConfig{}}
	var dialCount int
	service.Onboarding.SSHDialer = func(context.Context, string, *ssh.ClientConfig) (TrainingSSHClient, error) {
		dialCount++
		return nil, errors.New("dial must not be reached")
	}
	actorID := pgtype.UUID{Bytes: [16]byte{81, 82, 83, 84, 85, 86, 87, 88, 89, 90, 91, 92, 93, 94, 95, 96}, Valid: true}
	for _, target := range []string{"127.0.0.1", "169.254.169.254", "0.0.0.0", "::", "::1", "fe80::1", "224.0.0.1"} {
		_, _, err := service.CreateTrainingWorkerOnboarding(context.Background(), actorID, actorID, TrainingOnboardingRequest{
			Mode: "ssh", TargetHost: target, TargetPort: 22, SSHUser: "tester", SSHPassword: "password", TrustOnFirstUse: true,
		})
		if !errors.Is(err, ErrTrainingOnboardingTarget) {
			t.Errorf("target %s returned %v, want ErrTrainingOnboardingTarget", target, err)
		}
	}
	if dialCount != 0 {
		t.Fatalf("SSRF rejection attempted %d SSH dial(s)", dialCount)
	}
}

func TestTrainingOnboardingCancelRevokesWorkerAndCleansRemoteCompose(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.HeartbeatTimeout = 10 * time.Second
	var tokenMu sync.Mutex
	var workerToken string
	var downReached = make(chan struct{})
	var downOnce sync.Once
	mock := newMockTrainingSSHServer(t, "ssh-password", func(command string, input []byte) (string, error) {
		if strings.Contains(command, ".env.worker") && len(input) > 0 {
			for _, line := range strings.Split(string(input), "\n") {
				if strings.HasPrefix(line, "TRAINING_WORKER_TOKEN=") {
					tokenMu.Lock()
					workerToken = strings.TrimPrefix(line, "TRAINING_WORKER_TOKEN=")
					tokenMu.Unlock()
				}
			}
		}
		if strings.Contains(command, "docker compose") && strings.Contains(command, "down --remove-orphans") {
			downOnce.Do(func() { close(downReached) })
		}
		return defaultMockTrainingSSHHandler(command, input)
	})
	service.Onboarding.SSHDialer = mock.dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		current, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
		if err == nil && current.WorkerID.Valid && current.CurrentStep == "wait_heartbeat" {
			row = current
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !row.WorkerID.Valid {
		t.Fatalf("onboarding did not register a worker before cancellation")
	}
	workerBefore, err := service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: row.WorkerID})
	if err != nil {
		t.Fatalf("read worker before cancellation: %v", err)
	}
	tokenMu.Lock()
	token := workerToken
	tokenMu.Unlock()
	if token == "" {
		t.Fatal("remote .env.worker did not contain a worker token")
	}
	cancelled, err := service.CancelTrainingWorkerOnboarding(context.Background(), workspaceID, row.ID)
	if err != nil {
		t.Fatalf("cancel onboarding: %v", err)
	}
	if cancelled.State != "cancelled" {
		t.Fatalf("cancelled onboarding state = %q", cancelled.State)
	}
	if _, err := service.AuthenticateWorker(context.Background(), row.WorkerID, workerBefore.TokenGeneration, token); !errors.Is(err, ErrTrainingUnauthorized) {
		t.Fatalf("old worker token authenticated after cancel returned: %v", err)
	}
	final := waitTrainingOnboardingTerminal(t, service, workspaceID, row.ID)
	if final.State != "cancelled" {
		t.Fatalf("onboarding state after cancellation = %q", final.State)
	}
	assertTrainingOnboardingStepsFinished(t, final)
	waitTrainingOnboardingRunStopped(t, service, row.ID)
	select {
	case <-downReached:
	case <-time.After(5 * time.Second):
		t.Fatal("remote compose down was not executed")
	}
	remoteCleanupCommands := strings.Join(mock.commandList(), "\n")
	if !strings.Contains(remoteCleanupCommands, "rm -f -- '/srv/aimodel/mock/deploy/.env.worker'") {
		t.Fatalf("remote .env.worker removal was not attempted: %s", remoteCleanupCommands)
	}

	var worker db.TrainingWorker
	revokeDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(revokeDeadline) {
		current, getErr := service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: row.WorkerID})
		if getErr == nil {
			worker = current
			if worker.State == "revoked" {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if worker.State != "revoked" {
		t.Fatalf("worker state after cancellation = %q", worker.State)
	}
	if _, err := service.AuthenticateWorker(context.Background(), row.WorkerID, workerBefore.TokenGeneration, token); !errors.Is(err, ErrTrainingUnauthorized) {
		t.Fatalf("old worker token authenticated after cancellation: %v", err)
	}
}

func TestTrainingOnboardingCancelRevokesBeforeBlockedRemoteDownTimesOut(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.HeartbeatTimeout = 10 * time.Second
	service.Onboarding.CleanupTimeout = 2 * time.Second
	var tokenMu sync.Mutex
	var workerToken string
	downReached := make(chan struct{})
	releaseDown := make(chan struct{})
	var downOnce sync.Once
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(releaseDown) }) })
	mock := newMockTrainingSSHServer(t, "ssh-password", func(command string, input []byte) (string, error) {
		if strings.Contains(command, ".env.worker") && len(input) > 0 {
			for _, line := range strings.Split(string(input), "\n") {
				if strings.HasPrefix(line, "TRAINING_WORKER_TOKEN=") {
					tokenMu.Lock()
					workerToken = strings.TrimPrefix(line, "TRAINING_WORKER_TOKEN=")
					tokenMu.Unlock()
				}
			}
		}
		if strings.Contains(command, "docker compose") && strings.Contains(command, "down --remove-orphans") {
			downOnce.Do(func() { close(downReached) })
			<-releaseDown
		}
		return defaultMockTrainingSSHHandler(command, input)
	})
	service.Onboarding.SSHDialer = mock.dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		current, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
		if err == nil && current.WorkerID.Valid && current.CurrentStep == "wait_heartbeat" {
			row = current
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !row.WorkerID.Valid {
		t.Fatal("onboarding did not register a worker before cancellation")
	}
	workerBefore, err := service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: row.WorkerID})
	if err != nil {
		t.Fatalf("read worker before cancellation: %v", err)
	}
	tokenMu.Lock()
	token := workerToken
	tokenMu.Unlock()
	if token == "" {
		t.Fatal("remote .env.worker did not contain a worker token")
	}
	cancelResult := make(chan struct {
		row db.TrainingWorkerOnboarding
		err error
	}, 1)
	go func() {
		cancelled, cancelErr := service.CancelTrainingWorkerOnboarding(context.Background(), workspaceID, row.ID)
		cancelResult <- struct {
			row db.TrainingWorkerOnboarding
			err error
		}{row: cancelled, err: cancelErr}
	}()
	select {
	case <-downReached:
	case <-time.After(time.Second):
		t.Fatal("remote compose down did not start")
	}
	var cancelled db.TrainingWorkerOnboarding
	select {
	case result := <-cancelResult:
		if result.err != nil {
			t.Fatalf("cancel onboarding: %v", result.err)
		}
		cancelled = result.row
	case <-time.After(time.Second):
		t.Fatal("Cancel waited for remote down while it was still blocked")
	}
	if cancelled.State != "cancelled" {
		t.Fatalf("cancelled onboarding state = %q", cancelled.State)
	}
	if worker, getErr := service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: row.WorkerID}); getErr != nil {
		t.Fatalf("read worker while remote down was blocked: %v", getErr)
	} else if worker.State != "revoked" {
		t.Fatalf("worker state while remote down was blocked = %q, want revoked", worker.State)
	}
	if _, err := service.AuthenticateWorker(context.Background(), row.WorkerID, workerBefore.TokenGeneration, token); !errors.Is(err, ErrTrainingUnauthorized) {
		t.Fatalf("old worker token authenticated while remote down was blocked: %v", err)
	}
	select {
	case <-releaseDown:
		t.Fatal("remote down was released before token revocation was verified")
	default:
	}
	releaseOnce.Do(func() { close(releaseDown) })
	waitTrainingOnboardingRunStopped(t, service, row.ID)
	final := waitTrainingOnboardingTerminal(t, service, workspaceID, row.ID)
	if final.State != "cancelled" {
		t.Fatalf("blocked cleanup changed onboarding state to %q", final.State)
	}
	assertTrainingOnboardingStepsFinished(t, final)
}

func TestTrainingOnboardingCancelRequestTimeoutDoesNotCancelRevocationFlight(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.HeartbeatTimeout = 10 * time.Second
	service.Onboarding.CleanupTimeout = 300 * time.Millisecond
	service.onboardingRevokePolicy = trainingOnboardingRevokePolicy{
		cancelBudget: 2 * time.Second, retryBudget: 2 * time.Second,
		attemptTimeout: time.Second, initialBackoff: 5 * time.Millisecond, maximumBackoff: 10 * time.Millisecond,
	}
	var revokeCalls int
	var revokeMu sync.Mutex
	revokeStarted := make(chan struct{})
	service.onboardingRevokeAttempt = func(ctx context.Context, _ pgtype.UUID, _ pgtype.UUID) error {
		revokeMu.Lock()
		revokeCalls++
		revokeMu.Unlock()
		close(revokeStarted)
		select {
		case <-time.After(450 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	var workerToken string
	var tokenMu sync.Mutex
	downReached := make(chan struct{})
	releaseDown := make(chan struct{})
	var downOnce sync.Once
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(releaseDown) }) })
	mock := newMockTrainingSSHServer(t, "ssh-password", func(command string, input []byte) (string, error) {
		if strings.Contains(command, ".env.worker") && len(input) > 0 {
			for _, line := range strings.Split(string(input), "\n") {
				if strings.HasPrefix(line, "TRAINING_WORKER_TOKEN=") {
					tokenMu.Lock()
					workerToken = strings.TrimPrefix(line, "TRAINING_WORKER_TOKEN=")
					tokenMu.Unlock()
				}
			}
		}
		if strings.Contains(command, "docker compose") && strings.Contains(command, "down --remove-orphans") {
			downOnce.Do(func() { close(downReached) })
			<-releaseDown
		}
		return defaultMockTrainingSSHHandler(command, input)
	})
	service.Onboarding.SSHDialer = mock.dialer
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		current, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
		if err == nil && current.WorkerID.Valid && current.CurrentStep == "wait_heartbeat" {
			row = current
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !row.WorkerID.Valid {
		t.Fatal("onboarding did not register a worker before cancellation")
	}
	workerBefore, err := service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: row.WorkerID})
	if err != nil {
		t.Fatalf("read worker before cancellation: %v", err)
	}
	tokenMu.Lock()
	token := workerToken
	tokenMu.Unlock()
	if token == "" {
		t.Fatal("remote .env.worker did not contain a worker token")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	cancelStarted := time.Now()
	if _, err := service.CancelTrainingWorkerOnboarding(ctx, workspaceID, row.ID); err != nil {
		t.Fatalf("cancel onboarding with short caller context: %v", err)
	}
	if elapsed := time.Since(cancelStarted); elapsed < 250*time.Millisecond || elapsed > time.Second {
		t.Fatalf("Cancel elapsed %s, want it to honor the 300ms caller wait budget", elapsed)
	}
	select {
	case <-revokeStarted:
	case <-time.After(time.Second):
		t.Fatal("revocation flight did not start after caller context expired")
	}
	select {
	case <-downReached:
	case <-time.After(2 * time.Second):
		t.Fatal("deferred remote down did not start")
	}
	revokeMu.Lock()
	gotRevokeCalls := revokeCalls
	revokeMu.Unlock()
	if gotRevokeCalls == 0 {
		t.Fatal("revocation flight was not actually attempted")
	}
	worker := db.TrainingWorker{}
	revokeDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(revokeDeadline) {
		worker, err = service.Queries.GetTrainingWorker(context.Background(), db.GetTrainingWorkerParams{WorkspaceID: workspaceID, ID: row.WorkerID})
		if err == nil && worker.State == "revoked" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("read worker while cleanup remained blocked: %v", err)
	}
	if worker.State != "revoked" {
		t.Fatalf("worker state after caller timeout = %q, want revoked", worker.State)
	}
	if _, err := service.AuthenticateWorker(context.Background(), row.WorkerID, workerBefore.TokenGeneration, token); !errors.Is(err, ErrTrainingUnauthorized) {
		t.Fatalf("old worker token authenticated after caller timeout: %v", err)
	}
	releaseOnce.Do(func() { close(releaseDown) })
	waitTrainingOnboardingRunStopped(t, service, row.ID)
}

func TestTrainingOnboardingFailedDeferredCleanupClosesClientAndRemovesRun(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.HeartbeatTimeout = 10 * time.Second
	service.Onboarding.CleanupTimeout = 200 * time.Millisecond
	mock := newMockTrainingSSHServer(t, "ssh-password", func(command string, input []byte) (string, error) {
		if strings.Contains(command, "down --remove-orphans") || strings.Contains(command, "rm -f --") {
			return "injected cleanup failure", errors.New("injected cleanup failure")
		}
		return defaultMockTrainingSSHHandler(command, input)
	})
	trackingClient := &trackingTrainingSSHClient{closed: make(chan struct{})}
	service.Onboarding.SSHDialer = func(ctx context.Context, address string, config *ssh.ClientConfig) (TrainingSSHClient, error) {
		client, err := mock.dialer(ctx, address, config)
		if err != nil {
			return nil, err
		}
		trackingClient.inner = client
		return trackingClient, nil
	}
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		current, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
		if err == nil && current.WorkerID.Valid && current.CurrentStep == "wait_heartbeat" {
			row = current
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !row.WorkerID.Valid {
		t.Fatal("onboarding did not register a worker before cancellation")
	}
	service.onboardingMu.Lock()
	run := service.onboardingRemoteRuns[row.ID.String()]
	service.onboardingMu.Unlock()
	if run == nil {
		t.Fatal("onboarding remote run was not registered")
	}
	if _, err := service.CancelTrainingWorkerOnboarding(context.Background(), workspaceID, row.ID); err != nil {
		t.Fatalf("cancel onboarding: %v", err)
	}
	waitTrainingOnboardingRunStopped(t, service, row.ID)
	select {
	case <-trackingClient.closed:
	case <-time.After(time.Second):
		t.Fatal("SSH client Close was not called after cleanup failure")
	}
	if closes := trackingClient.closeCount(); closes != 1 {
		t.Fatalf("SSH client Close calls = %d, want 1", closes)
	}
	if !trackingClient.waitSessionsClosed(time.Second) {
		t.Fatal("SSH session close goroutines remained after the run exited")
	}
	run.mu.Lock()
	closed := run.closed
	closedDone := run.closedDone
	run.mu.Unlock()
	if !closed {
		t.Fatal("remote run was not marked closed after cleanup failure")
	}
	select {
	case <-closedDone:
	default:
		t.Fatal("remote run close notification was not delivered")
	}
	service.onboardingMu.Lock()
	_, retained := service.onboardingRemoteRuns[row.ID.String()]
	service.onboardingMu.Unlock()
	if retained {
		t.Fatal("remote run remained in map after deferred cleanup failure")
	}
}

func TestTrainingOnboardingRemoteSessionContextBoundsNewSession(t *testing.T) {
	newSessionRelease := make(chan struct{})
	newSessionStarted := make(chan struct{}, 1)
	client := &blockingNewSessionTrainingSSHClient{release: newSessionRelease, started: newSessionStarted, closed: make(chan struct{})}
	var newSessionReleaseOnce sync.Once
	releaseNewSession := func() { newSessionReleaseOnce.Do(func() { close(newSessionRelease) }) }
	t.Cleanup(releaseNewSession)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	remoteDone := make(chan error, 1)
	started := time.Now()
	go func() {
		_, err := runTrainingRemote(ctx, client, "blocked")
		remoteDone <- err
	}()
	var err error
	select {
	case err = <-remoteDone:
	case <-time.After(150 * time.Millisecond):
		cancel()
		releaseNewSession()
		err = <-remoteDone
		t.Fatalf("runTrainingRemote waited for blocked NewSession, eventual error %v", err)
	}
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("runTrainingRemote error = %v, want context deadline", err)
	}
	if elapsed := time.Since(started); elapsed > 150*time.Millisecond {
		t.Fatalf("runTrainingRemote waited %s for blocked NewSession", elapsed)
	}
	releaseNewSession()
}

func TestTrainingOnboardingRemoteCleanupDoesNotHoldGlobalLockDuringNewSession(t *testing.T) {
	newSessionRelease := make(chan struct{})
	newSessionStarted := make(chan struct{}, 4)
	client := &blockingNewSessionTrainingSSHClient{release: newSessionRelease, started: newSessionStarted, closed: make(chan struct{})}
	var releaseOnce sync.Once
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.CleanupTimeout = 120 * time.Millisecond
	row, _, err := service.CreateTrainingWorkerOnboarding(context.Background(), workspaceID, pgtype.UUID{Bytes: [16]byte{9, 8, 7, 6, 5, 4, 3, 2, 1, 2, 3, 4, 5, 6, 7, 8}, Valid: true}, TrainingOnboardingRequest{Mode: "command", NodeName: "blocked-session"})
	if err != nil {
		t.Fatalf("create onboarding row: %v", err)
	}
	run := &trainingOnboardingRemoteRun{service: service, client: client, workspaceID: workspaceID, onboardingID: row.ID, hostDataDir: "/srv/aimodel/mock"}
	service.onboardingMu.Lock()
	if service.onboardingRemoteRuns == nil {
		service.onboardingRemoteRuns = make(map[string]*trainingOnboardingRemoteRun)
	}
	service.onboardingRemoteRuns[row.ID.String()] = run
	service.onboardingMu.Unlock()
	cleanupDone := make(chan struct{})
	go func() {
		run.requestCleanup(context.Background())
		close(cleanupDone)
	}()
	select {
	case <-newSessionStarted:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("cleanup did not enter fake NewSession")
	}

	cancelReachedPostCommit := make(chan struct{})
	service.onboardingAfterCancelCommit = func() { close(cancelReachedPostCommit) }
	cancelDone := make(chan error, 1)
	cancelFinished := make(chan struct{})
	go func() {
		_, cancelErr := service.CancelTrainingWorkerOnboarding(context.Background(), workspaceID, row.ID)
		cancelDone <- cancelErr
		close(cancelFinished)
	}()
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(newSessionRelease) })
		select {
		case <-cancelFinished:
		case <-time.After(time.Second):
		}
	})
	cancelCommitted := false
	select {
	case <-cancelReachedPostCommit:
		cancelCommitted = true
	case <-time.After(100 * time.Millisecond):
	}
	mapLockDone := make(chan struct{})
	go func() {
		service.onboardingMu.Lock()
		service.onboardingMu.Unlock()
		close(mapLockDone)
	}()
	mapLockAvailable := false
	select {
	case <-mapLockDone:
		mapLockAvailable = true
	case <-time.After(100 * time.Millisecond):
	}
	cleanupReturnedWithinBudget := false
	select {
	case <-cleanupDone:
		cleanupReturnedWithinBudget = true
	case <-time.After(500 * time.Millisecond):
	}
	releaseOnce.Do(func() { close(newSessionRelease) })
	select {
	case cancelErr := <-cancelDone:
		if cancelErr != nil {
			t.Fatalf("cancel onboarding: %v", cancelErr)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not return after fake NewSession was released")
	}
	select {
	case <-cleanupDone:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not finish after fake NewSession was released")
	}
	if !cancelCommitted {
		t.Error("Cancel could not reach its post-commit point while remote cleanup was blocked")
	}
	if !mapLockAvailable {
		t.Error("onboardingMu was held while SSH NewSession was blocked")
	}
	if !cleanupReturnedWithinBudget {
		t.Error("cleanup did not return after its context budget")
	}
	service.onboardingMu.Lock()
	if service.onboardingRemoteRuns[row.ID.String()] == run {
		delete(service.onboardingRemoteRuns, row.ID.String())
	}
	service.onboardingMu.Unlock()
	_ = client.Close()
}

func TestTrainingOnboardingCommandExchangeRollsBackCodeOnValidationFailure(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	actorID := pgtype.UUID{Bytes: [16]byte{101, 102, 103, 104, 105, 106, 107, 108, 109, 110, 111, 112, 113, 114, 115, 116}, Valid: true}
	row, code, err := service.CreateTrainingWorkerOnboarding(context.Background(), workspaceID, actorID, TrainingOnboardingRequest{Mode: "command", NodeName: "command-node"})
	if err != nil {
		t.Fatalf("create command onboarding: %v", err)
	}
	invalid := TrainingWorkerBootstrapRegistration{Hostname: strings.Repeat("x", 256)}
	if _, err := service.ExchangeTrainingWorkerBootstrap(context.Background(), code, invalid); !errors.Is(err, ErrTrainingInvalid) {
		t.Fatalf("invalid exchange error = %v, want ErrTrainingInvalid", err)
	}
	current, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
	if err != nil {
		t.Fatalf("read command onboarding after failed exchange: %v", err)
	}
	if current.BootstrapCodeUsedAt.Valid || current.State != "pending" {
		t.Fatalf("failed exchange consumed code or changed state: used=%v state=%q", current.BootstrapCodeUsedAt.Valid, current.State)
	}
	response, err := service.ExchangeTrainingWorkerBootstrap(context.Background(), code, TrainingWorkerBootstrapRegistration{Hostname: "command-host"})
	if err != nil {
		t.Fatalf("retry command exchange: %v", err)
	}
	if !response.WorkerID.Valid || response.Token == "" {
		t.Fatal("successful command exchange did not return worker credentials")
	}
	current, err = service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
	if err != nil {
		t.Fatalf("read command onboarding after successful exchange: %v", err)
	}
	if current.State != "succeeded" || !current.BootstrapCodeUsedAt.Valid || !current.WorkerID.Valid {
		t.Fatalf("successful exchange did not converge state: state=%q used=%v worker=%v", current.State, current.BootstrapCodeUsedAt.Valid, current.WorkerID.Valid)
	}
}

func TestTrainingOnboardingCommandExchangeAllowsOnlyOneConcurrentConsumer(t *testing.T) {
	service, pool, workspaceID := newTrainingOnboardingTestService(t)
	actorID := pgtype.UUID{Bytes: [16]byte{117, 118, 119, 120, 121, 122, 123, 124, 125, 126, 127, 128, 129, 130, 131, 132}, Valid: true}
	row, code, err := service.CreateTrainingWorkerOnboarding(context.Background(), workspaceID, actorID, TrainingOnboardingRequest{Mode: "command", NodeName: "concurrent-command-node"})
	if err != nil {
		t.Fatalf("create command onboarding: %v", err)
	}
	registration := TrainingWorkerBootstrapRegistration{Hostname: "concurrent-host"}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, exchangeErr := service.ExchangeTrainingWorkerBootstrap(context.Background(), code, registration)
			results <- exchangeErr
		}()
	}
	var successes int
	var codeFailures int
	for range 2 {
		exchangeErr := <-results
		if exchangeErr == nil {
			successes++
		} else if errors.Is(exchangeErr, ErrTrainingOnboardingCode) {
			codeFailures++
		}
	}
	if successes != 1 || codeFailures != 1 {
		t.Fatalf("concurrent exchange results: successes=%d code_failures=%d", successes, codeFailures)
	}
	var workerCount int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM training_worker WHERE workspace_id=$1", workspaceID).Scan(&workerCount); err != nil {
		t.Fatalf("count command workers: %v", err)
	}
	if workerCount != 1 {
		t.Fatalf("concurrent exchange created %d workers", workerCount)
	}
	current, err := service.Queries.GetTrainingWorkerOnboarding(context.Background(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: workspaceID, ID: row.ID})
	if err != nil || current.State != "succeeded" {
		t.Fatalf("command onboarding state = %q, err=%v", current.State, err)
	}
}

type onboardingStreamSession struct {
	buffer bytes.Buffer
}

func (s *onboardingStreamSession) StdinPipe() (io.WriteCloser, error) {
	return &onboardingStreamWriter{buffer: &s.buffer}, nil
}
func (s *onboardingStreamSession) CombinedOutput(string) ([]byte, error) { return nil, nil }
func (s *onboardingStreamSession) Start(string) error                    { return nil }
func (s *onboardingStreamSession) Wait() error                           { return nil }
func (s *onboardingStreamSession) Close() error                          { return nil }

type onboardingStreamWriter struct{ buffer *bytes.Buffer }

func (w *onboardingStreamWriter) Write(value []byte) (int, error) { return w.buffer.Write(value) }
func (w *onboardingStreamWriter) Close() error                    { return nil }

type onboardingStreamClient struct{ session *onboardingStreamSession }

func (c *onboardingStreamClient) NewSession() (TrainingSSHSession, error) { return c.session, nil }
func (c *onboardingStreamClient) Close() error                            { return nil }

func TestTrainingImageBundleStreamIgnoresShortHTTPTimeoutAndHonorsCancel(t *testing.T) {
	payload := []byte("slow image bundle payload")
	digest := sha256.Sum256(payload)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		time.Sleep(60 * time.Millisecond)
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	service := &TrainingService{Onboarding: TrainingOnboardingConfig{PlatformPublicURL: server.URL, HTTPClient: &http.Client{Timeout: 10 * time.Millisecond}}}
	session := &onboardingStreamSession{}
	client := &onboardingStreamClient{session: session}
	worker := db.TrainingWorker{ID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, TokenGeneration: 1}
	err := service.streamTrainingImageBundle(context.Background(), client, worker, []byte("token"), TrainingImageBundle{Name: "worker.tar.gz", SHA256: hex.EncodeToString(digest[:])})
	if err != nil {
		t.Fatalf("slow bundle stream failed despite request-context timeout ownership: %v", err)
	}
	if !bytes.Equal(session.buffer.Bytes(), payload) {
		t.Fatalf("streamed bundle = %q, want %q", session.buffer.Bytes(), payload)
	}

	cancelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer cancelServer.Close()
	service.Onboarding.PlatformPublicURL = cancelServer.URL
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err = service.streamTrainingImageBundle(ctx, client, worker, []byte("token"), TrainingImageBundle{Name: "worker.tar.gz", SHA256: hex.EncodeToString(digest[:])})
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled bundle stream error = %v, want context deadline", err)
	}
}

func TestTrainingOnboardingPanicIsRecoveredAndPersisted(t *testing.T) {
	service, _, workspaceID := newTrainingOnboardingTestService(t)
	service.Onboarding.SSHDialer = func(context.Context, string, *ssh.ClientConfig) (TrainingSSHClient, error) {
		panic("injected onboarding dial panic")
	}
	row := createTrainingSSHOnboarding(t, service, workspaceID)
	final := waitTrainingOnboardingTerminal(t, service, workspaceID, row.ID)
	if final.State != "failed" || final.ErrorCode != "onboarding_panic" {
		t.Fatalf("panic recovery row = state=%q code=%q message=%q", final.State, final.ErrorCode, final.ErrorMessage)
	}
	if !strings.Contains(final.ErrorMessage, "injected onboarding dial panic") {
		t.Fatalf("panic message was not persisted: %q", final.ErrorMessage)
	}
}
