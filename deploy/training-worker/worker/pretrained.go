package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type pretrainedRecipe struct {
	ModelSpec        string `json:"model_spec"`
	TaskType         string `json:"task_type"`
	Pretrained       bool   `json:"pretrained"`
	PretrainedDigest string `json:"pretrained_digest"`
}

type PretrainedWeight struct {
	ModelSpec    string `json:"model_spec"`
	TaskType     string `json:"task_type"`
	Filename     string `json:"filename,omitempty"`
	RelativePath string `json:"relative_path,omitempty"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size,omitempty"`
}

type PretrainedManifest struct {
	Weights []PretrainedWeight `json:"weights"`
	Items   []PretrainedWeight `json:"items,omitempty"`
}

func (c *Client) PretrainedManifest(ctx context.Context, claim *Claim) (PretrainedManifest, error) {
	var manifest PretrainedManifest
	response, err := c.request(ctx, http.MethodGet, "/api/training-workers/v1/pretrained/manifest", nil, "", "")
	if err != nil {
		return manifest, err
	}
	if err := c.decodeResponse(response, &manifest); err != nil {
		return manifest, err
	}
	if len(manifest.Weights) == 0 {
		manifest.Weights = manifest.Items
	}
	return manifest, nil
}

func (c *Client) DownloadPretrainedFile(ctx context.Context, claim *Claim, filename string, destination *os.File, offset int64) error {
	if !safePretrainedFilename(filename) {
		return fmt.Errorf("invalid pretrained filename")
	}
	for attempt := 0; attempt < 2; attempt++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Config.BaseURL+"/api/training-workers/v1/pretrained/files/"+url.PathEscape(filename), nil)
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+c.Config.Token)
		request.Header.Set("X-Training-Worker-ID", c.Config.WorkerID)
		request.Header.Set("X-Training-Worker-Generation", strconv.Itoa(c.Config.Generation))
		if offset > 0 {
			request.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}
		response, err := c.HTTP.Do(request)
		if err != nil {
			return err
		}
		if response.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0 {
			_ = response.Body.Close()
			if err := destination.Truncate(0); err != nil {
				return err
			}
			offset = 0
			continue
		}
		if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
			err := c.decodeResponse(response, nil)
			return err
		}
		if offset > 0 && response.StatusCode == http.StatusOK {
			if err := destination.Truncate(0); err != nil {
				_ = response.Body.Close()
				return err
			}
			offset = 0
		}
		if _, err := destination.Seek(offset, io.SeekStart); err != nil {
			_ = response.Body.Close()
			return err
		}
		_, copyErr := io.Copy(destination, response.Body)
		_ = response.Body.Close()
		return copyErr
	}
	return fmt.Errorf("pretrained download range could not be recovered")
}

func safePretrainedFilename(filename string) bool {
	if filename == "" || filepath.Base(filename) != filename || filename == "." || filename == ".." || strings.Contains(filename, "..") {
		return false
	}
	for _, char := range filename {
		if (char >= rune(97) && char <= rune(122)) || (char >= rune(65) && char <= rune(90)) || (char >= rune(48) && char <= rune(57)) || strings.ContainsRune("._-", char) {
			continue
		}
		return false
	}
	return true
}

func loadPretrainedManifest(filename string) (PretrainedManifest, error) {
	var manifest PretrainedManifest
	data, err := os.ReadFile(filename)
	if err != nil {
		return manifest, err
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, err
	}
	if len(manifest.Weights) == 0 {
		manifest.Weights = manifest.Items
	}
	return manifest, nil
}

func findPretrainedWeight(manifest PretrainedManifest, recipe pretrainedRecipe) (PretrainedWeight, bool) {
	for _, weight := range manifest.Weights {
		if weight.Filename == "" {
			weight.Filename = weight.RelativePath
		}
		if weight.ModelSpec == recipe.ModelSpec && weight.TaskType == recipe.TaskType && (recipe.PretrainedDigest == "" || strings.EqualFold(weight.SHA256, recipe.PretrainedDigest)) {
			return weight, true
		}
	}
	return PretrainedWeight{}, false
}

func fileSHA256(filename string) (string, error) {
	file, err := os.Open(filename)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (w *Worker) ensurePretrained(ctx context.Context, claim *Claim, recipeJSON []byte) error {
	w.pretrainedMu.Lock()
	defer w.pretrainedMu.Unlock()

	var recipe pretrainedRecipe
	if err := json.Unmarshal(recipeJSON, &recipe); err != nil {
		return fmt.Errorf("invalid training recipe: %w", err)
	}
	if !recipe.Pretrained {
		return nil
	}
	manifestPath := filepath.Join(w.Config.PretrainedDir, "PRETRAINED_WEIGHTS_MANIFEST.json")
	manifest, _ := loadPretrainedManifest(manifestPath)
	weight, found := findPretrainedWeight(manifest, recipe)
	if found && safePretrainedFilename(weight.Filename) {
		filename := filepath.Join(w.Config.PretrainedDir, weight.Filename)
		if digest, err := fileSHA256(filename); err == nil && strings.EqualFold(digest, weight.SHA256) {
			return nil
		}
	}
	manifest, err := w.Client.PretrainedManifest(ctx, claim)
	if err != nil {
		return fmt.Errorf("pretrained manifest unavailable: %w", err)
	}
	weight, found = findPretrainedWeight(manifest, recipe)
	if !found || !safePretrainedFilename(weight.Filename) || len(weight.SHA256) != 64 {
		return errors.New("matching pretrained weights were not found")
	}
	if _, err := hex.DecodeString(weight.SHA256); err != nil {
		return errors.New("matching pretrained weights have an invalid sha256")
	}
	if _, err := os.Stat(w.Config.PretrainedDir); err != nil {
		if err := os.MkdirAll(w.Config.PretrainedDir, 0750); err != nil {
			return err
		}
	}
	finalName := filepath.Join(w.Config.PretrainedDir, weight.Filename)
	partialName := finalName + ".partial"
	temporary, err := os.OpenFile(partialName, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	offset := int64(0)
	if info, statErr := temporary.Stat(); statErr == nil {
		offset = info.Size()
	}
	if err := w.Client.DownloadPretrainedFile(ctx, claim, weight.Filename, temporary, offset); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("pretrained weights download failed: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	digest, err := fileSHA256(temporaryName)
	if err != nil || !strings.EqualFold(digest, weight.SHA256) {
		if err == nil {
			err = errors.New("pretrained weights sha256 mismatch")
		}
		_ = os.Remove(temporaryName)
		return err
	}
	if err := os.Rename(temporaryName, finalName); err != nil {
		return err
	}
	manifest.Weights = appendOrReplacePretrainedWeight(manifest.Weights, weight)
	manifest.Items = nil
	return writePretrainedManifestAtomically(manifestPath, manifest)
}

func appendOrReplacePretrainedWeight(weights []PretrainedWeight, next PretrainedWeight) []PretrainedWeight {
	for index := range weights {
		if weights[index].ModelSpec == next.ModelSpec && weights[index].TaskType == next.TaskType {
			weights[index] = next
			return weights
		}
	}
	return append(weights, next)
}

func writePretrainedManifestAtomically(filename string, manifest PretrainedManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(filename), ".pretrained-manifest-*")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if err := temporary.Chmod(0600); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(append(data, '\n')); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryName, filename)
}
