package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/multica-ai/multica/server/internal/assetimport"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/trainingexec"
)

func configuredAssetTraining(h *handler.Handler) (*service.AssetTrainingService, error) {
	s := &service.AssetTrainingService{Queries: h.Queries, TxStarter: h.TxStarter, Transfers: h.AssetTransfers, Executors: map[string]trainingexec.Executor{}}
	policyFile, root := os.Getenv("ASSET_TRAINING_RUNNERS_FILE"), os.Getenv("ASSET_TRAINING_LOCAL_DIR")
	if policyFile == "" && root == "" {
		return s, nil
	}
	if policyFile == "" || root == "" || !filepath.IsAbs(root) || s.Transfers == nil {
		return nil, errors.New("training requires private asset storage, ASSET_TRAINING_RUNNERS_FILE and an absolute ASSET_TRAINING_LOCAL_DIR")
	}
	var policy struct {
		Version int `json:"version"`
		Runners []struct {
			trainingexec.CommandConfig
			PlanningLimit      *trainingexec.Resources `json:"planning_limit,omitempty"`
			PlanningConfigKeys []string                `json:"planning_config_keys,omitempty"`
		} `json:"runners"`
	}
	if err := assetimport.ReadPrivateJSON(policyFile, &policy, 64<<10); err != nil {
		return nil, errors.New("invalid private training runner policy")
	}
	if policy.Version != 1 || len(policy.Runners) == 0 || len(policy.Runners) > 16 {
		return nil, errors.New("training runner policy requires version 1 and 1-16 runners")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil || real != filepath.Clean(root) {
		return nil, errors.New("training cache cannot contain a symlink ancestor")
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&0077 != 0 {
		return nil, errors.New("training cache must be a private directory")
	}
	attachment := os.Getenv("LOCAL_UPLOAD_DIR")
	if attachment == "" {
		attachment = "./uploads"
	}
	for _, other := range []string{os.Getenv("ASSET_STORAGE_LOCAL_DIR"), attachment} {
		if other == "" {
			continue
		}
		absolute, err := filepath.Abs(other)
		if err != nil {
			return nil, err
		}
		if resolved, e := filepath.EvalSymlinks(absolute); e == nil {
			absolute = resolved
		}
		if real == absolute || strings.HasPrefix(real, absolute+string(filepath.Separator)) || strings.HasPrefix(absolute, real+string(filepath.Separator)) {
			return nil, errors.New("training cache must be separate from asset and attachment storage")
		}
	}
	s.PlanningLimits = map[string]trainingexec.Resources{}
	s.PlanningConfigKeys = map[string][]string{}
	for _, config := range policy.Runners {
		if _, exists := s.Executors[config.ID]; exists {
			return nil, errors.New("duplicate training runner identity")
		}
		executor, err := trainingexec.NewCommand(config.CommandConfig)
		if err != nil {
			return nil, err
		}
		s.Executors[config.ID] = executor
		if config.PlanningLimit != nil {
			if !config.PlanningLimit.Allows(*config.PlanningLimit) || len(config.PlanningConfigKeys) > 100 {
				return nil, errors.New("invalid training runner planning policy")
			}
			s.PlanningLimits[config.ID] = *config.PlanningLimit
			s.PlanningConfigKeys[config.ID] = config.PlanningConfigKeys
		}
	}
	s.Root = real
	return s, nil
}
