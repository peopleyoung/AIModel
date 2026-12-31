package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"golang.org/x/sys/unix"
)

func (h *Handler) TrainingWorkerOnboardingConfig(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.trainingWorkspace(w, r, false, true); !ok {
		return
	}
	writeJSON(w, http.StatusOK, h.Training.TrainingPlatformConfig())
}

func decodeTrainingOnboardingRequest(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(r.Body).Decode(out); err != nil {
		writeError(w, http.StatusBadRequest, "invalid training onboarding request")
		return false
	}
	return true
}

func (h *Handler) TrainingWorkerOnboardingCreate(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, actor, ok := h.trainingWorkspace(w, r, true, true)
	if !ok {
		return
	}
	var in service.TrainingOnboardingRequest
	if !decodeTrainingOnboardingRequest(w, r, &in) {
		return
	}
	row, code, err := s.CreateTrainingWorkerOnboarding(r.Context(), ws, actor, in)
	if err != nil {
		trainingOnboardingHTTPError(w, err, r)
		return
	}
	response := service.TrainingWorkerOnboardingView(row)
	if code != "" {
		config := s.TrainingPlatformConfig()
		publicURL, _ := config["platform_public_url"].(string)
		publicURL = strings.TrimRight(publicURL, "/")
		response["bootstrap_code"] = code
		response["install_command"] = "curl -fsSL " + shellQuoteHTTP(publicURL+"/api/training-workers/v1/install.sh?code="+url.QueryEscape(code)) + " | sudo bash"
	}
	writeJSON(w, http.StatusCreated, response)
}

func (h *Handler) TrainingWorkerOnboardingList(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, _, ok := h.trainingWorkspace(w, r, false, true)
	if !ok {
		return
	}
	rows, err := s.Queries.ListTrainingWorkerOnboardings(r.Context(), db.ListTrainingWorkerOnboardingsParams{WorkspaceID: ws, PageLimit: 50})
	if err != nil {
		trainingHTTPError(w, err, r)
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, service.TrainingWorkerOnboardingView(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) TrainingWorkerOnboardingGet(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, _, ok := h.trainingWorkspace(w, r, false, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "onboardingId"), "onboarding_id")
	if !ok {
		return
	}
	row, err := s.Queries.GetTrainingWorkerOnboarding(r.Context(), db.GetTrainingWorkerOnboardingParams{WorkspaceID: ws, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "training onboarding not found")
		return
	}
	if err != nil {
		trainingHTTPError(w, err, r)
		return
	}
	writeJSON(w, http.StatusOK, service.TrainingWorkerOnboardingView(row))
}

func (h *Handler) TrainingWorkerOnboardingDelete(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, _, ok := h.trainingWorkspace(w, r, true, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "onboardingId"), "onboarding_id")
	if !ok {
		return
	}
	if err := s.DeleteTrainingWorkerOnboarding(r.Context(), ws, id); err != nil {
		if errors.Is(err, service.ErrTrainingOnboardingBusy) {
			writeErrorCode(w, http.StatusConflict, "training_onboarding_busy", "wait for onboarding and token cleanup to finish before deleting this record")
			return
		}
		trainingHTTPError(w, err, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) TrainingWorkerOnboardingCancel(w http.ResponseWriter, r *http.Request) {
	s, ok := h.trainingService(w)
	if !ok {
		return
	}
	ws, _, ok := h.trainingWorkspace(w, r, true, true)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "onboardingId"), "onboarding_id")
	if !ok {
		return
	}
	row, err := s.CancelTrainingWorkerOnboarding(r.Context(), ws, id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "training onboarding not found")
		return
	}
	if err != nil {
		trainingHTTPError(w, err, r)
		return
	}
	writeJSON(w, http.StatusOK, service.TrainingWorkerOnboardingView(row))
}

func shellQuoteHTTP(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func (h *Handler) TrainingWorkerInstallScript(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if len(code) != 64 {
		writeErrorCode(w, http.StatusBadRequest, "invalid_bootstrap_code", "bootstrap code is invalid")
		return
	}
	if h.Training == nil {
		writeError(w, http.StatusServiceUnavailable, "training service unavailable")
		return
	}
	row, err := h.Training.TrainingWorkerBootstrap(r.Context(), code)
	if err != nil {
		trainingOnboardingHTTPError(w, err, r)
		return
	}
	config := h.Training.TrainingPlatformConfig()
	publicURL, _ := config["platform_public_url"].(string)
	response := renderTrainingInstallScript(strings.TrimRight(publicURL, "/"), code, row.HostDataDir)
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, response)
}

func renderTrainingInstallScript(platformURL, code, hostDataDir string) string {
	script := fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
PLATFORM_BASE_URL=%s
BOOTSTRAP_CODE=%s
TRAINING_HOST_DATA_DIR=%s
DEPLOY_DIR="$TRAINING_HOST_DATA_DIR/deploy"
mkdir -p "$TRAINING_HOST_DATA_DIR/cache" "$TRAINING_HOST_DATA_DIR/pretrained" "$TRAINING_HOST_DATA_DIR/worker-config" "$DEPLOY_DIR"
command -v docker >/dev/null
docker info >/dev/null
GPU_CSV=""
if command -v nvidia-smi >/dev/null 2>&1 && docker info --format '{{json .Runtimes}}' | grep -qi 'nvidia'; then
  GPU_CSV="$(nvidia-smi --query-gpu=index,uuid,name,memory.total,memory.free --format=csv,noheader,nounits || true)"
fi
DOCKER_GID="$(stat -c '%%g' /var/run/docker.sock)"
HOSTNAME_VALUE="$(hostname)"
AVAILABLE_KIB="$(df -Pk "$TRAINING_HOST_DATA_DIR" | awk 'NR==2 {print $4}')"
[ "${AVAILABLE_KIB:-0}" -ge 1048576 ]
curl -fsSL --max-time 15 "$PLATFORM_BASE_URL/readyz" >/dev/null
GPU_JSON="$(GPU_CSV="$GPU_CSV" python3 - <<'PY'
import json
import os

gpus = []
for line in os.environ["GPU_CSV"].splitlines():
    parts = [part.strip() for part in line.split(",")]
    if len(parts) < 5:
        continue
    try:
        index = int(parts[0])
        total = int(parts[3]) * 1024 * 1024
        free = int(parts[4]) * 1024 * 1024
    except ValueError:
        continue
    gpus.append({"index": index, "uuid": parts[1], "model": parts[2], "memory_bytes": total, "free_memory_bytes": free})
ordered = [gpu["index"] for gpu in gpus]
p2p = [[left == right for right in range(len(gpus))] for left in range(len(gpus))]
print(json.dumps({"compute_type": "gpu" if gpus else "cpu", "cpu_count": os.cpu_count() or 1, "ordered_indices": ordered, "gpus": gpus, "p2p_matrix": p2p}))
PY
)"
PAYLOAD="$(HOSTNAME_VALUE="$HOSTNAME_VALUE" GPU_JSON="$GPU_JSON" python3 -c 'import json,os; print(json.dumps({"hostname":os.environ["HOSTNAME_VALUE"],"hardware":json.loads(os.environ["GPU_JSON"])}))')"
BOOTSTRAP_CODE_URLENCODED="$(BOOTSTRAP_CODE="$BOOTSTRAP_CODE" python3 -c 'import os; from urllib.parse import quote; print(quote(os.environ["BOOTSTRAP_CODE"], safe=""))')"
RESPONSE="$(curl -fsSL -X POST "$PLATFORM_BASE_URL/api/training-workers/v1/bootstrap/exchange?code=$BOOTSTRAP_CODE_URLENCODED" -H 'Content-Type: application/json' --data "$PAYLOAD")"
export DEPLOY_DIR DOCKER_GID
umask 077
RESPONSE="$RESPONSE" python3 - <<'PY'
__TRAINING_WORKER_ENV_WRITER__
PY
TRAINING_WORKER_IMAGE="$(printf '%%s' "$RESPONSE" | python3 -c 'import json,sys; print(json.load(sys.stdin)["worker_image"])')"
TRAINING_RUNTIME_IMAGE="$(printf '%%s' "$RESPONSE" | python3 -c 'import json,sys; print(json.load(sys.stdin)["runtime_image"])')"
TRAINING_WORKER_ID="$(printf '%%s' "$RESPONSE" | python3 -c 'import json,sys; print(json.load(sys.stdin)["worker_id"])')"
TRAINING_WORKER_GENERATION="$(printf '%%s' "$RESPONSE" | python3 -c 'import json,sys; print(json.load(sys.stdin)["generation"])')"
TRAINING_WORKER_TOKEN="$(printf '%%s' "$RESPONSE" | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')"
OFFLINE_BUNDLES_AVAILABLE="$(printf '%%s' "$RESPONSE" | python3 -c 'import json,sys; print(str(json.load(sys.stdin).get("offline_bundles_available",False)).lower())')"
export PLATFORM_BASE_URL TRAINING_WORKER_ID TRAINING_WORKER_GENERATION TRAINING_WORKER_TOKEN OFFLINE_BUNDLES_AVAILABLE
load_training_image() {
  local image="$1"
  docker image inspect "$image" >/dev/null 2>&1 && return 0
  if [ "$OFFLINE_BUNDLES_AVAILABLE" = "true" ]; then
    TRAINING_IMAGE_TARGET="$image" python3 - <<'PY'
import gzip, hashlib, json, os, shutil, subprocess, tempfile
from urllib.parse import quote
from urllib.request import Request, urlopen
base = os.environ["PLATFORM_BASE_URL"].rstrip("/")
headers = {"Authorization": "Bearer " + os.environ["TRAINING_WORKER_TOKEN"], "X-Training-Worker-ID": os.environ["TRAINING_WORKER_ID"], "X-Training-Worker-Generation": os.environ["TRAINING_WORKER_GENERATION"]}
manifest = json.load(urlopen(Request(base + "/api/training-workers/v1/bundles/images/manifest", headers=headers)))
bundles = manifest.get("bundles", manifest.get("images", [])) if isinstance(manifest, dict) else manifest
target = os.environ["TRAINING_IMAGE_TARGET"]
bundle = next((item for item in bundles if item.get("image") == target or item.get("name") == target), None)
name = bundle.get("name", "") if bundle else ""
digest_value = bundle.get("sha256", "").lower() if bundle else ""
if not name or name in (".", "..") or "/" in name or "\\" in name or ".." in name or len(digest_value) != 64 or any(char not in "0123456789abcdef" for char in digest_value):
    raise SystemExit("offline image bundle is missing")
archive = tempfile.NamedTemporaryFile(prefix="aimodel-image-", delete=False)
archive_name = archive.name
digest = hashlib.sha256()
try:
    with urlopen(Request(base + "/api/training-workers/v1/bundles/images/" + quote(name, safe=""), headers=headers)) as source:
        while True:
            chunk = source.read(1024 * 1024)
            if not chunk:
                break
            digest.update(chunk)
            archive.write(chunk)
    archive.close()
    if digest.hexdigest().lower() != digest_value:
        raise SystemExit("offline image bundle sha256 mismatch")
    loader = subprocess.Popen(["docker", "load"], stdin=subprocess.PIPE)
    with open(archive_name, "rb") as compressed, gzip.GzipFile(fileobj=compressed) as image_stream:
        shutil.copyfileobj(image_stream, loader.stdin)
    loader.stdin.close()
    if loader.wait() != 0:
        raise SystemExit("docker load failed")
finally:
    try:
        os.unlink(archive_name)
    except FileNotFoundError:
        pass
PY
  else
    docker pull "$image"
  fi
}
load_training_image "$TRAINING_WORKER_IMAGE"
load_training_image "$TRAINING_RUNTIME_IMAGE"
cat > "$DEPLOY_DIR/docker-compose.worker.yml" <<'YAML'
services:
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
YAML
chown -R 10001:10001 "$TRAINING_HOST_DATA_DIR"
docker compose -f "$DEPLOY_DIR/docker-compose.worker.yml" --env-file "$DEPLOY_DIR/.env.worker" up -d
`, shellQuoteHTTP(platformURL), shellQuoteHTTP(code), shellQuoteHTTP(hostDataDir))
	return strings.Replace(script, "__TRAINING_WORKER_ENV_WRITER__", trainingWorkerEnvWriterPython, 1)
}

const trainingWorkerEnvWriterPython = `import json
import os

d = json.loads(os.environ["RESPONSE"])

def required_string(name):
    value = d.get(name)
    if not isinstance(value, str) or not value:
        raise SystemExit("invalid bootstrap response field: " + name)
    return value

def env_value(value):
    value = str(value)
    if any(char in value for char in "\r\n\0"):
        raise SystemExit("invalid bootstrap response environment value")
    value = value.replace("\\", "\\\\").replace('"', '\\"').replace("$", "$$")
    return '"' + value + '"'

worker_id = required_string("worker_id")
for field in ("platform_base_url", "worker_image", "token", "node_name", "runtime_image", "host_data_dir"):
    required_string(field)
generation = d.get("generation")
max_parallel_jobs = d.get("max_parallel_jobs")
if not isinstance(generation, int) or isinstance(generation, bool) or generation < 1:
    raise SystemExit("invalid bootstrap response field: generation")
if not isinstance(max_parallel_jobs, int) or isinstance(max_parallel_jobs, bool) or max_parallel_jobs < 1:
    raise SystemExit("invalid bootstrap response field: max_parallel_jobs")
labels = d.get("labels")
labels = {} if labels is None else labels
if not isinstance(labels, dict) or any(not isinstance(key, str) or not isinstance(value, str) for key, value in labels.items()):
    raise SystemExit("invalid bootstrap response field: labels")
lines = [
    "PLATFORM_BASE_URL=" + env_value(d["platform_base_url"]),
    "TRAINING_WORKER_IMAGE=" + env_value(d["worker_image"]),
    "TRAINING_WORKER_ID=" + env_value(worker_id),
    "TRAINING_WORKER_GENERATION=" + env_value(generation),
    "TRAINING_WORKER_TOKEN=" + env_value(d["token"]),
    "TRAINING_WORKER_NODE_NAME=" + env_value(d["node_name"]),
    "TRAINING_RUNTIME_IMAGE=" + env_value(d["runtime_image"]),
    "TRAINING_HOST_DATA_DIR=" + env_value(d["host_data_dir"]),
    "TRAINING_MAX_PARALLEL_JOBS=" + env_value(max_parallel_jobs),
    "DOCKER_GID=" + env_value(os.environ["DOCKER_GID"]),
    "TRAINING_WORKER_LABELS=" + env_value(",".join(key + "=" + value for key, value in sorted(labels.items()))),
]
filename = os.path.join(os.environ["DEPLOY_DIR"], ".env.worker")
with open(filename, "w", encoding="utf-8") as output:
    output.write("\n".join(lines) + "\n")
os.chmod(filename, 0o600)
`

func (h *Handler) TrainingWorkerBootstrapExchange(w http.ResponseWriter, r *http.Request) {
	if h.Training == nil {
		writeError(w, http.StatusServiceUnavailable, "training service unavailable")
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	var body struct {
		Code string `json:"code"`
		service.TrainingWorkerBootstrapRegistration
	}
	if !decodeTrainingOnboardingRequest(w, r, &body) {
		return
	}
	if code == "" {
		code = strings.TrimSpace(body.Code)
	}
	out, err := h.Training.ExchangeTrainingWorkerBootstrap(r.Context(), code, body.TrainingWorkerBootstrapRegistration)
	if err != nil {
		trainingOnboardingHTTPError(w, err, r)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func trainingOnboardingHTTPError(w http.ResponseWriter, err error, requests ...*http.Request) {
	switch {
	case errors.Is(err, service.ErrTrainingOnboardingTarget):
		writeErrorCode(w, http.StatusBadRequest, "training_onboarding_target_not_allowed", "target address is not allowed")
	case errors.Is(err, service.ErrTrainingOnboardingInvalidInput):
		writeErrorCode(w, http.StatusBadRequest, "invalid_training_onboarding", "training onboarding input is invalid")
	case errors.Is(err, service.ErrTrainingOnboardingCode):
		writeErrorCode(w, http.StatusUnauthorized, "invalid_bootstrap_code", "bootstrap code is invalid, expired, or already used")
	case errors.Is(err, service.ErrTrainingOnboardingCancelled):
		writeErrorCode(w, http.StatusConflict, "training_onboarding_cancelled", "training onboarding was cancelled")
	default:
		trainingHTTPError(w, err, requests...)
	}
}

func safeTrainingManagedFilename(value string) bool {
	return value != "" && filepath.Base(value) == value && value != "." && value != ".." && !strings.ContainsAny(value, `/\\`) && !strings.Contains(value, "..")
}

func serveTrainingManagedFile(w http.ResponseWriter, r *http.Request, directory, filename string) {
	if !safeTrainingManagedFilename(filename) || directory == "" {
		writeError(w, http.StatusBadRequest, "invalid managed filename")
		return
	}
	rootPath, err := filepath.Abs(directory)
	if err != nil {
		writeError(w, http.StatusNotFound, "managed file not found")
		return
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "managed file not found")
		return
	}
	defer root.Close()
	rootDirectory, err := root.Open(".")
	if err != nil {
		writeError(w, http.StatusNotFound, "managed file not found")
		return
	}
	defer rootDirectory.Close()
	rootInfo, err := rootDirectory.Stat()
	if err != nil || !rootInfo.IsDir() {
		writeError(w, http.StatusNotFound, "managed file not found")
		return
	}

	// Confirm the opened root is the directory currently named by rootPath and
	// reject a symlink at that final path component. The Root handle remains
	// pinned for the subsequent openat call even if the path is replaced.
	pathFD, err := unix.Open(rootPath, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) {
		writeError(w, http.StatusNotFound, "managed file not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "managed file unavailable")
		return
	}
	pathRoot := os.NewFile(uintptr(pathFD), rootPath)
	if pathRoot == nil {
		_ = unix.Close(pathFD)
		writeError(w, http.StatusInternalServerError, "managed file unavailable")
		return
	}
	defer pathRoot.Close()
	pathInfo, err := pathRoot.Stat()
	if err != nil || !os.SameFile(rootInfo, pathInfo) {
		writeError(w, http.StatusNotFound, "managed file not found")
		return
	}

	// Root.Open follows in-root symlinks. Open the single safe filename against
	// the pinned root descriptor with O_NOFOLLOW so final-component symlinks
	// are rejected atomically without a stat/open race.
	fileFD, err := unix.Openat(int(rootDirectory.Fd()), filename, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOENT) {
		writeError(w, http.StatusNotFound, "managed file not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "managed file unavailable")
		return
	}
	file := os.NewFile(uintptr(fileFD), filename)
	if file == nil {
		_ = unix.Close(fileFD)
		writeError(w, http.StatusInternalServerError, "managed file unavailable")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeError(w, http.StatusNotFound, "managed file not found")
		return
	}
	http.ServeContent(w, r, filename, info.ModTime(), file)
}

func (h *Handler) TrainingImageBundleManifest(w http.ResponseWriter, r *http.Request) {
	if _, ok := trainingWorkerFrom(r); !ok {
		writeError(w, http.StatusUnauthorized, "worker authentication required")
		return
	}
	serveTrainingManagedFile(w, r, h.Training.Onboarding.ImageBundlesDir, "IMAGES_MANIFEST.json")
}

func (h *Handler) TrainingImageBundle(w http.ResponseWriter, r *http.Request) {
	if _, ok := trainingWorkerFrom(r); !ok {
		writeError(w, http.StatusUnauthorized, "worker authentication required")
		return
	}
	serveTrainingManagedFile(w, r, h.Training.Onboarding.ImageBundlesDir, chi.URLParam(r, "name"))
}

func (h *Handler) TrainingPretrainedManifest(w http.ResponseWriter, r *http.Request) {
	if _, ok := trainingWorkerFrom(r); !ok {
		writeError(w, http.StatusUnauthorized, "worker authentication required")
		return
	}
	serveTrainingManagedFile(w, r, h.Training.Onboarding.PretrainedDir, "PRETRAINED_WEIGHTS_MANIFEST.json")
}

func (h *Handler) TrainingPretrainedFile(w http.ResponseWriter, r *http.Request) {
	if _, ok := trainingWorkerFrom(r); !ok {
		writeError(w, http.StatusUnauthorized, "worker authentication required")
		return
	}
	serveTrainingManagedFile(w, r, h.Training.Onboarding.PretrainedDir, chi.URLParam(r, "filename"))
}
