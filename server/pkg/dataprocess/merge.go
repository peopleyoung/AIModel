package dataprocess

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/pkg/annotation"
)

const (
	PathConflictPrefix = "prefix_with_alias"
	PathConflictSuffix = "rename_suffix"

	LabelMergeByName       = "by_name"
	LabelMergeMapping      = "mapping"
	LabelMergeKeepSeparate = "keep_separate"

	DupAnnKeepFirst = "keep_first"
	DupAnnUnion     = "union"
)

// MergeSourceImage describes one image entry from a source dataset version.
type MergeSourceImage struct {
	SourceIdx    int
	SourceAlias  string
	FileID       string
	RelativePath string
	SHA256       string
	SizeBytes    int64
	Width        int
	Height       int
	ContentType  string
}

// MergeSourceDataset represents one input dataset version participating in a merge.
type MergeSourceDataset struct {
	AssetID   string
	VersionID string
	Alias     string
	Images    []MergeSourceImage
	Coco      *annotation.CocoDoc
}

// MergeOptions configures how multiple source versions are combined.
type MergeOptions struct {
	DedupBySHA256             bool              `json:"dedup_by_sha256"`
	PathConflictStrategy      string            `json:"path_conflict_strategy"`
	LabelMergeStrategy        string            `json:"label_merge_strategy"`
	LabelMapping              map[string]string `json:"label_mapping,omitempty"`
	DuplicateAnnotationPolicy string            `json:"duplicate_annotation_policy"`
}

func NormalizeMergeOptions(in MergeOptions) MergeOptions {
	out := in
	if out.PathConflictStrategy != PathConflictSuffix {
		out.PathConflictStrategy = PathConflictPrefix
	}
	switch out.LabelMergeStrategy {
	case LabelMergeMapping, LabelMergeKeepSeparate:
	default:
		out.LabelMergeStrategy = LabelMergeByName
	}
	if out.DuplicateAnnotationPolicy != DupAnnUnion {
		out.DuplicateAnnotationPolicy = DupAnnKeepFirst
	}
	return out
}

// MergedImagePlan binds one final output relative path to the winning source image.
type MergedImagePlan struct {
	FinalPath      string `json:"final_path"`
	SourceIdx      int    `json:"source_idx"`
	SourceAssetID  string `json:"source_asset_id"`
	SourceVersion  string `json:"source_version_id"`
	SourceFileID   string `json:"source_file_id"`
	SourceRelPath  string `json:"source_relative_path"`
	SHA256         string `json:"sha256"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	ContentType    string `json:"content_type"`
}

// MergePlanResult holds the deterministic merge output plan, optional merged CocoDoc, and summary metrics.
type MergePlanResult struct {
	Images              []MergedImagePlan  `json:"images"`
	Coco                *annotation.CocoDoc `json:"-"`
	TotalSourceImages   int                `json:"total_source_images"`
	OutputImages        int                `json:"output_images"`
	DedupedImages       int                `json:"deduped_images"`
	PathConflicts       int                `json:"path_conflicts"`
	MergedCategories    []string           `json:"merged_categories"`
	TotalAnnotations    int                `json:"total_annotations"`
	UnannotatedSources  []string           `json:"unannotated_sources,omitempty"`
	DedupSamples        []string           `json:"dedup_samples,omitempty"`
}

func sanitizeAlias(alias string, idx int) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(alias) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	s := strings.Trim(b.String(), "_")
	if s == "" {
		return fmt.Sprintf("src_%d", idx+1)
	}
	return s
}

// PlanDatasetMerge deterministically resolves paths, cross-source SHA-256 deduplication,
// and COCO category/annotation fusion across 2+ source dataset versions.
func PlanDatasetMerge(sources []MergeSourceDataset, opts MergeOptions) (MergePlanResult, error) {
	if len(sources) < 2 {
		return MergePlanResult{}, fmt.Errorf("merge requires at least 2 source dataset versions")
	}
	if len(sources) > 20 {
		return MergePlanResult{}, fmt.Errorf("merge supports at most 20 source dataset versions")
	}
	opts = NormalizeMergeOptions(opts)

	// Detect path collisions across sources up front.
	pathCount := map[string]int{}
	for _, src := range sources {
		for _, img := range src.Images {
			pathCount[annotation.CleanRelativePath(img.RelativePath)]++
		}
	}

	res := MergePlanResult{}
	usedPaths := map[string]bool{}
	seenSHA := map[string]int{} // sha256 -> index in res.Images
	// Track which output image index each (sourceIdx, cleanSourceRelPath) maps to.
	type srcImgKey struct {
		srcIdx int
		rel    string
	}
	srcToOutputIdx := map[srcImgKey]int{}
	hasAnyCoco := false

	for si, src := range sources {
		alias := sanitizeAlias(src.Alias, si)
		if src.Coco != nil {
			hasAnyCoco = true
		} else {
			res.UnannotatedSources = append(res.UnannotatedSources, alias)
		}
		for _, img := range src.Images {
			res.TotalSourceImages++
			cleanRel := annotation.CleanRelativePath(img.RelativePath)
			if opts.DedupBySHA256 && img.SHA256 != "" {
				if existingIdx, dup := seenSHA[img.SHA256]; dup {
					res.DedupedImages++
					srcToOutputIdx[srcImgKey{si, cleanRel}] = existingIdx
					if len(res.DedupSamples) < 20 {
						res.DedupSamples = append(res.DedupSamples, fmt.Sprintf("%s/%s == %s", alias, cleanRel, res.Images[existingIdx].FinalPath))
					}
					continue
				}
			}
			candidate := cleanRel
			if pathCount[cleanRel] > 1 || usedPaths[candidate] {
				res.PathConflicts++
				if opts.PathConflictStrategy == PathConflictPrefix {
					candidate = path.Join(alias, cleanRel)
				}
			}
			if usedPaths[candidate] {
				dir := path.Dir(candidate)
				base := path.Base(candidate)
				ext := path.Ext(base)
				stem := strings.TrimSuffix(base, ext)
				for k := 2; ; k++ {
					alt := fmt.Sprintf("%s_%d%s", stem, k, ext)
					if dir != "." && dir != "" {
						alt = path.Join(dir, alt)
					}
					if !usedPaths[alt] {
						candidate = alt
						break
					}
				}
			}
			usedPaths[candidate] = true
			outIdx := len(res.Images)
			if img.SHA256 != "" {
				seenSHA[img.SHA256] = outIdx
			}
			srcToOutputIdx[srcImgKey{si, cleanRel}] = outIdx
			res.Images = append(res.Images, MergedImagePlan{
				FinalPath:     candidate,
				SourceIdx:     si,
				SourceAssetID: src.AssetID,
				SourceVersion: src.VersionID,
				SourceFileID:  img.FileID,
				SourceRelPath: cleanRel,
				SHA256:        img.SHA256,
				Width:         img.Width,
				Height:        img.Height,
				ContentType:   img.ContentType,
			})
		}
	}
	res.OutputImages = len(res.Images)
	if res.OutputImages > MaxOutputImages {
		return MergePlanResult{}, fmt.Errorf("merged dataset size %d exceeds maximum allowed limit %d", res.OutputImages, MaxOutputImages)
	}

	if hasAnyCoco {
		merged := annotation.CocoDoc{
			Info: annotation.CocoInfo{
				Description: fmt.Sprintf("Merged dataset from %d source versions", len(sources)),
				Version:     "1.0",
			},
			Images:      make([]annotation.CocoImage, len(res.Images)),
			Annotations: make([]annotation.CocoAnnotation, 0),
			Categories:  make([]annotation.CocoCategory, 0),
		}
		for i, img := range res.Images {
			merged.Images[i] = annotation.CocoImage{
				ID:       i + 1,
				FileName: img.FinalPath,
				Width:    img.Width,
				Height:   img.Height,
			}
		}

		catKeyToID := map[string]int{}
		ensureCategory := func(name, key, color, supercat string) int {
			norm := strings.ToLower(strings.TrimSpace(name))
			if id, ok := catKeyToID[norm]; ok {
				return id
			}
			id := len(merged.Categories) + 1
			catKeyToID[norm] = id
			merged.Categories = append(merged.Categories, annotation.CocoCategory{
				ID:            id,
				Name:          strings.TrimSpace(name),
				Key:           key,
				Color:         color,
				Supercategory: supercat,
			})
			return id
		}

		annotatedOutputImg := map[int]bool{}
		nextAnnID := 1
		for si, src := range sources {
			if src.Coco == nil {
				continue
			}
			alias := sanitizeAlias(src.Alias, si)
			srcCatToMerged := make(map[int]int, len(src.Coco.Categories))
			for _, c := range annotation.SortedCategories(*src.Coco) {
				targetName := strings.TrimSpace(c.Name)
				switch opts.LabelMergeStrategy {
				case LabelMergeMapping:
					if mapped, ok := opts.LabelMapping[targetName]; ok && strings.TrimSpace(mapped) != "" {
						targetName = strings.TrimSpace(mapped)
					} else if mapped, ok := opts.LabelMapping[c.Key]; ok && strings.TrimSpace(mapped) != "" {
						targetName = strings.TrimSpace(mapped)
					}
				case LabelMergeKeepSeparate:
					targetName = alias + "_" + targetName
				}
				srcCatToMerged[c.ID] = ensureCategory(targetName, c.Key, c.Color, c.Supercategory)
			}

			srcImgIDToOutIdx := make(map[int]int, len(src.Coco.Images))
			for _, ci := range src.Coco.Images {
				clean := annotation.CleanRelativePath(ci.FileName)
				if outIdx, ok := srcToOutputIdx[srcImgKey{si, clean}]; ok {
					srcImgIDToOutIdx[ci.ID] = outIdx
					if merged.Images[outIdx].Width == 0 && ci.Width > 0 {
						merged.Images[outIdx].Width = ci.Width
					}
					if merged.Images[outIdx].Height == 0 && ci.Height > 0 {
						merged.Images[outIdx].Height = ci.Height
					}
				}
			}

			annsBySrcImg := annotation.GroupAnnotationsByImage(*src.Coco)
			// Iterate deterministically in COCO image ID order.
			srcImgIDs := make([]int, 0, len(srcImgIDToOutIdx))
			for imgID := range srcImgIDToOutIdx {
				srcImgIDs = append(srcImgIDs, imgID)
			}
			slices.Sort(srcImgIDs)

			for _, srcImgID := range srcImgIDs {
				outIdx := srcImgIDToOutIdx[srcImgID]
				anns := annsBySrcImg[srcImgID]
				if len(anns) == 0 {
					continue
				}
				if annotatedOutputImg[outIdx] && opts.DuplicateAnnotationPolicy == DupAnnKeepFirst {
					continue
				}
				for _, a := range anns {
					newCatID, ok := srcCatToMerged[a.CategoryID]
					if !ok {
						continue
					}
					cp := a
					cp.ID = nextAnnID
					nextAnnID++
					cp.ImageID = outIdx + 1
					cp.CategoryID = newCatID
					merged.Annotations = append(merged.Annotations, cp)
				}
				annotatedOutputImg[outIdx] = true
			}
		}

		res.Coco = &merged
		res.TotalAnnotations = len(merged.Annotations)
		res.MergedCategories = make([]string, 0, len(merged.Categories))
		for _, c := range merged.Categories {
			res.MergedCategories = append(res.MergedCategories, c.Name)
		}
	}

	return res, nil
}
