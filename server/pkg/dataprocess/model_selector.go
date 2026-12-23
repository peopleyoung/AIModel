package dataprocess

import (
	"slices"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/pkg/annotation"
)

const (
	ModelSelectionBestMatching = "best_matching"
	ModelSelectionExplicit     = "explicit"

	LabelMatchExact    = "exact"
	LabelMatchSuperset = "superset"
	LabelMatchPartial  = "partial"
	LabelMatchNone     = "none"
)

// ModelCandidate represents one published & verified model asset version with its
// resolved classes, weight files, and latest evaluation metrics.
type ModelCandidate struct {
	AssetID          string             `json:"asset_id"`
	AssetName        string             `json:"asset_name"`
	VersionID        string             `json:"version_id"`
	VersionLabel     string             `json:"version_label"`
	Framework        string             `json:"framework,omitempty"`
	TaskType         string             `json:"task_type,omitempty"`
	Format           string             `json:"format,omitempty"`
	InputSize        int                `json:"input_size,omitempty"`
	Classes          []string           `json:"classes"`
	ReviewStatus     string             `json:"review_status"`
	PublishedAt      time.Time          `json:"published_at"`
	HasWeights       bool               `json:"has_weights"`
	WeightsRelPath   string             `json:"weights_relative_path,omitempty"`
	WeightsObjectKey string             `json:"-"`
	EvaluationID     string             `json:"evaluation_id,omitempty"`
	EvaluationSplit  string             `json:"evaluation_split,omitempty"`
	EvalMetrics      map[string]float64 `json:"eval_metrics,omitempty"`
	MetadataMetrics  map[string]float64 `json:"metadata_metrics,omitempty"`
}

// ModelMatchOptions tunes candidate filtering and ranking.
type ModelMatchOptions struct {
	SelectionMode      string            `json:"selection_mode"` // best_matching | explicit
	ModelAssetID       string            `json:"model_asset_id,omitempty"`
	ModelVersionID     string            `json:"model_version_id,omitempty"`
	MetricKey          string            `json:"metric_key,omitempty"`
	AllowSuperset      bool              `json:"allow_superset"`
	AllowPartialLabels bool              `json:"allow_partial_labels,omitempty"`
	LabelMapping       map[string]string `json:"label_mapping,omitempty"` // model_class -> task label_id
}

// EvaluatedModelMatch captures compatibility, label alignment, and metric score for one model.
type EvaluatedModelMatch struct {
	Candidate      ModelCandidate    `json:"candidate"`
	Eligible       bool              `json:"eligible"`
	RejectReason   string            `json:"reject_reason,omitempty"`
	LabelMatchKind string            `json:"label_match_kind"`        // exact | superset | partial | none
	LabelMapping   map[string]string `json:"label_mapping,omitempty"` // model_class_name -> task_label_id
	MissingLabels  []string          `json:"missing_labels,omitempty"`
	IgnoredClasses []string          `json:"ignored_classes,omitempty"`
	MetricSource   string            `json:"metric_source,omitempty"` // asset_evaluation | metadata | none
	MetricKey      string            `json:"metric_key,omitempty"`
	MetricPriority int               `json:"metric_priority"` // lower is better (0 = highest)
	MetricScore    float64           `json:"metric_score"`
	HasMetric      bool              `json:"has_metric"`
}

// ModelSelectionReport is the auditable result returned by annotation_find_matching_models
// and saved inside dataset_processing_job.report.
type ModelSelectionReport struct {
	SelectionMode string                `json:"selection_mode"`
	Selected      *EvaluatedModelMatch  `json:"selected,omitempty"`
	Candidates    []EvaluatedModelMatch `json:"candidates"`
	RejectedCount int                   `json:"rejected_count"`
}

func normLabel(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func geometryCompatible(taskGeoms []string, modelTaskType string) bool {
	mt := normLabel(modelTaskType)
	if mt == "" {
		return true
	}
	needsSeg := false
	needsBBox := false
	for _, g := range taskGeoms {
		switch normLabel(g) {
		case "bbox":
			needsBBox = true
		case "polygon", "mask":
			needsSeg = true
		}
	}
	isSegModel := strings.Contains(mt, "seg") || mt == "mask" || mt == "polygon"
	isDetModel := strings.Contains(mt, "det") || mt == "bbox" || mt == "detection" || mt == "object_detection"
	if needsSeg && !needsBBox {
		return isSegModel
	}
	if needsBBox {
		return isDetModel || isSegModel
	}
	return true
}

func metricPriorityChain(taskGeoms []string, explicitKey string) []string {
	hasBBox := slices.Contains(taskGeoms, "bbox")
	hasSeg := slices.Contains(taskGeoms, "mask") || slices.Contains(taskGeoms, "polygon")
	var base []string
	if hasSeg && !hasBBox {
		base = []string{"mask_map50_95", "mask_map50", "miou", "map50_95", "map50", "f1", "precision", "accuracy"}
	} else {
		base = []string{"map50_95", "map_50_95", "map", "map50", "map_50", "f1", "precision", "recall", "accuracy"}
	}
	if k := normLabel(explicitKey); k != "" {
		out := []string{k}
		for _, b := range base {
			if b != k {
				out = append(out, b)
			}
		}
		return out
	}
	return base
}

func resolvePrimaryMetric(c ModelCandidate, chain []string) (source, key string, priority int, score float64, ok bool) {
	lookup := func(m map[string]float64) (string, int, float64, bool) {
		if len(m) == 0 {
			return "", len(chain) + 1, 0, false
		}
		lowerMap := make(map[string]struct {
			orig string
			val  float64
		}, len(m))
		for k, v := range m {
			lowerMap[normLabel(k)] = struct {
				orig string
				val  float64
			}{orig: k, val: v}
		}
		for idx, want := range chain {
			if hit, exists := lowerMap[want]; exists {
				return hit.orig, idx, hit.val, true
			}
		}
		return "", len(chain) + 1, 0, false
	}
	if k, pri, val, found := lookup(c.EvalMetrics); found {
		return "asset_evaluation", k, pri, val, true
	}
	if k, pri, val, found := lookup(c.MetadataMetrics); found {
		return "metadata", k, pri, val, true
	}
	return "none", "", len(chain) + 1, 0, false
}

// SelectMatchingModels evaluates all candidate model versions against an annotation task spec,
// filtering by weight availability, geometry compatibility, and label consistency, then
// ranking eligible candidates deterministically by evaluation metrics.
func SelectMatchingModels(spec annotation.SpecPayload, candidates []ModelCandidate, opts ModelMatchOptions) ModelSelectionReport {
	mode := opts.SelectionMode
	if mode != ModelSelectionExplicit {
		mode = ModelSelectionBestMatching
	}
	chain := metricPriorityChain(spec.GeometryTypes, opts.MetricKey)

	taskByNormID := make(map[string]annotation.LabelDefinition, len(spec.Labels))
	taskByNormName := make(map[string]annotation.LabelDefinition, len(spec.Labels))
	for _, l := range spec.Labels {
		taskByNormID[normLabel(l.ID)] = l
		taskByNormName[normLabel(l.Name)] = l
	}

	explicitMapNorm := make(map[string]string, len(opts.LabelMapping))
	for mk, tv := range opts.LabelMapping {
		explicitMapNorm[normLabel(mk)] = strings.TrimSpace(tv)
	}

	report := ModelSelectionReport{
		SelectionMode: mode,
		Candidates:    make([]EvaluatedModelMatch, 0, len(candidates)),
	}

	for _, c := range candidates {
		if mode == ModelSelectionExplicit {
			if opts.ModelAssetID != "" && c.AssetID != opts.ModelAssetID {
				continue
			}
			if opts.ModelVersionID != "" && c.VersionID != opts.ModelVersionID {
				continue
			}
		}
		if strings.EqualFold(strings.TrimSpace(c.ReviewStatus), "rejected") {
			report.RejectedCount++
			report.Candidates = append(report.Candidates, EvaluatedModelMatch{Candidate: c, RejectReason: "模型版本已驳回", LabelMatchKind: LabelMatchNone, LabelMapping: map[string]string{}})
			continue
		}

		ev := EvaluatedModelMatch{
			Candidate:      c,
			LabelMatchKind: LabelMatchNone,
			LabelMapping:   map[string]string{},
		}
		ev.MetricSource, ev.MetricKey, ev.MetricPriority, ev.MetricScore, ev.HasMetric = resolvePrimaryMetric(c, chain)

		if !c.HasWeights {
			ev.RejectReason = "模型版本缺少权重文件 (role=weights)"
			report.RejectedCount++
			report.Candidates = append(report.Candidates, ev)
			continue
		}
		if !geometryCompatible(spec.GeometryTypes, c.TaskType) {
			ev.RejectReason = "模型任务形态与标注几何类型不兼容 (" + c.TaskType + ")"
			report.RejectedCount++
			report.Candidates = append(report.Candidates, ev)
			continue
		}

		matchedTaskIDs := map[string]bool{}
		for _, rawClass := range c.Classes {
			nc := normLabel(rawClass)
			if nc == "" {
				continue
			}
			var targetID string
			if mapped, ok := explicitMapNorm[nc]; ok && mapped != "" {
				if l, ok2 := taskByNormID[normLabel(mapped)]; ok2 {
					targetID = l.ID
				} else if l, ok2 := taskByNormName[normLabel(mapped)]; ok2 {
					targetID = l.ID
				}
			} else if l, ok := taskByNormID[nc]; ok {
				targetID = l.ID
			} else if l, ok := taskByNormName[nc]; ok {
				targetID = l.ID
			}
			if targetID != "" {
				ev.LabelMapping[rawClass] = targetID
				matchedTaskIDs[targetID] = true
			} else {
				ev.IgnoredClasses = append(ev.IgnoredClasses, rawClass)
			}
		}

		for _, l := range spec.Labels {
			if !matchedTaskIDs[l.ID] {
				ev.MissingLabels = append(ev.MissingLabels, l.Name+" ("+l.ID+")")
			}
		}

		switch {
		case len(ev.MissingLabels) == 0 && len(ev.IgnoredClasses) == 0 && len(matchedTaskIDs) > 0:
			ev.LabelMatchKind = LabelMatchExact
			ev.Eligible = true
		case len(ev.MissingLabels) == 0 && len(matchedTaskIDs) > 0:
			ev.LabelMatchKind = LabelMatchSuperset
			if opts.AllowSuperset || mode == ModelSelectionExplicit {
				ev.Eligible = true
			} else {
				ev.RejectReason = "模型包含任务外多余类别且未允许超集匹配"
			}
		case len(matchedTaskIDs) > 0:
			ev.LabelMatchKind = LabelMatchPartial
			if mode == ModelSelectionExplicit && opts.AllowPartialLabels {
				ev.Eligible = true
			} else {
				ev.RejectReason = "模型未覆盖全部任务标签，缺失: " + strings.Join(ev.MissingLabels, ", ")
			}
		default:
			ev.LabelMatchKind = LabelMatchNone
			if len(c.Classes) == 0 {
				ev.RejectReason = "模型版本未声明标签列表 (metadata.classes)"
			} else {
				ev.RejectReason = "模型标签与任务标签完全不匹配"
			}
		}

		if !ev.Eligible {
			report.RejectedCount++
		}
		report.Candidates = append(report.Candidates, ev)
	}

	matchRank := func(kind string) int {
		switch kind {
		case LabelMatchExact:
			return 0
		case LabelMatchSuperset:
			return 1
		case LabelMatchPartial:
			return 2
		default:
			return 3
		}
	}

	slices.SortFunc(report.Candidates, func(a, b EvaluatedModelMatch) int {
		// 1. Eligible before rejected.
		if a.Eligible != b.Eligible {
			if a.Eligible {
				return -1
			}
			return 1
		}
		// 2. Exact label match before superset before partial.
		if ra, rb := matchRank(a.LabelMatchKind), matchRank(b.LabelMatchKind); ra != rb {
			return ra - rb
		}
		// 3. Evaluated metric before unevaluated.
		if a.HasMetric != b.HasMetric {
			if a.HasMetric {
				return -1
			}
			return 1
		}
		// 4. Higher-priority metric key (e.g. mAP50_95 before mAP50).
		if a.HasMetric && b.HasMetric {
			if a.MetricPriority != b.MetricPriority {
				return a.MetricPriority - b.MetricPriority
			}
			// Same metric key: higher score wins.
			if a.MetricScore > b.MetricScore {
				return -1
			}
			if a.MetricScore < b.MetricScore {
				return 1
			}
		}
		// 5. Human-approved review status wins ties.
		aApp := a.Candidate.ReviewStatus == "approved"
		bApp := b.Candidate.ReviewStatus == "approved"
		if aApp != bApp {
			if aApp {
				return -1
			}
			return 1
		}
		// 6. Newer published_at wins ties.
		if a.Candidate.PublishedAt.After(b.Candidate.PublishedAt) {
			return -1
		}
		if b.Candidate.PublishedAt.After(a.Candidate.PublishedAt) {
			return 1
		}
		return strings.Compare(a.Candidate.VersionID, b.Candidate.VersionID)
	})

	if len(report.Candidates) > 0 && report.Candidates[0].Eligible {
		best := report.Candidates[0]
		report.Selected = &best
	}
	return report
}
