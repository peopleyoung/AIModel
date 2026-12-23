package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
)

func collectArtifacts(root string) ([]Artifact, error) {
	allowed := map[string]string{
		"weights/best.pt": "source_weights", "weights/best.onnx": "weights", "metadata/labels.json": "metadata",
		"metadata/model_metadata.json": "metadata", "metrics/metrics.json": "metrics", "TRAINING_REPORT.json": "report",
		"plots/results.png": "report", "plots/confusion_matrix.png": "report", "plots/val_batch0_pred.jpg": "report",
	}
	var artifacts []Artifact
	err := filepath.Walk(root, func(name string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, name)
		if err != nil || relative == "." || filepath.IsAbs(relative) || relative != filepath.Clean(relative) {
			return fmt.Errorf("invalid output path")
		}
		relative = filepath.ToSlash(relative)
		role, ok := allowed[relative]
		if !ok {
			return fmt.Errorf("undeclared training output: %s", relative)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("training output must be a regular file")
		}
		digest, size, err := hashFile(name)
		if err != nil {
			return err
		}
		artifacts = append(artifacts, Artifact{RelativePath: relative, Role: role, Size: size, SHA256: digest})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(artifacts, func(i, j int) bool { return artifacts[i].RelativePath < artifacts[j].RelativePath })
	return artifacts, nil
}

func hashFile(name string) (string, int64, error) {
	file, err := os.Open(name)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	digest := sha256.New()
	size, err := io.Copy(digest, file)
	return hex.EncodeToString(digest.Sum(nil)), size, err
}

func uploadArtifacts(ctx context.Context, client *Client, claim *Claim, root string) error {
	artifacts, err := collectArtifacts(root)
	if err != nil {
		return err
	}
	for _, artifact := range artifacts {
		session, err := client.BeginUpload(ctx, claim, artifact)
		if err != nil {
			return err
		}
		file, err := os.Open(filepath.Join(root, filepath.FromSlash(artifact.RelativePath)))
		if err != nil {
			return err
		}
		partSize := session.PartSize
		if partSize < 5<<20 || partSize > 64<<20 {
			_ = file.Close()
			return fmt.Errorf("invalid server part size")
		}
		completed := map[int32]bool{}
		for _, part := range session.CompletedParts {
			completed[part] = true
		}
		for number := int32(1); number <= session.PartCount; number++ {
			if completed[number] {
				continue
			}
			length := partSize
			if number == session.PartCount {
				length = artifact.Size - int64(number-1)*partSize
			}
			if length < 0 {
				_ = file.Close()
				return fmt.Errorf("invalid output part length")
			}
			if _, err := file.Seek(int64(number-1)*partSize, io.SeekStart); err != nil {
				_ = file.Close()
				return err
			}
			data := make([]byte, length)
			if _, err := io.ReadFull(file, data); err != nil && !(err == io.EOF && length == 0) {
				_ = file.Close()
				return err
			}
			if err := client.UploadPart(ctx, claim, session.ID, int(number), partSize, artifact.Size, data); err != nil {
				_ = file.Close()
				return err
			}
		}
		_ = file.Close()
		if err := client.CompleteUpload(ctx, claim, session.ID); err != nil {
			return err
		}
	}
	return nil
}
