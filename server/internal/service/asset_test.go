package service

import (
	"errors"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"math"
	"strings"
	"testing"
	"time"
)

func TestAssetDeclarationValidation(t *testing.T) {
	valid := func() AssetVersionInput {
		return AssetVersionInput{Label: " v1 ", SourceSummary: " historical source "}
	}
	t.Run("partial declaration stays partial", func(t *testing.T) {
		v := valid()
		if err := normalizeAssetVersion(&v); err != nil {
			t.Fatal(err)
		}
		if v.Metadata.SampleCount != nil || len(v.Files) != 0 || v.Label != "v1" {
			t.Fatalf("invented evidence: %+v", v)
		}
	})
	cases := []struct {
		name   string
		mutate func(*AssetVersionInput)
	}{
		{"missing source", func(v *AssetVersionInput) { v.SourceSummary = " " }},
		{"directory path", func(v *AssetVersionInput) { v.Files = []AssetFileInput{{RelativePath: "."}} }},
		{"drive path", func(v *AssetVersionInput) { v.Files = []AssetFileInput{{RelativePath: "C:/weights.bin"}} }},
		{"absolute path", func(v *AssetVersionInput) { v.Files = []AssetFileInput{{RelativePath: "/data/x"}} }},
		{"traversal", func(v *AssetVersionInput) { v.Files = []AssetFileInput{{RelativePath: "../x"}} }},
		{"unclean path", func(v *AssetVersionInput) { v.Files = []AssetFileInput{{RelativePath: "a/../x"}} }},
		{"windows path", func(v *AssetVersionInput) { v.Files = []AssetFileInput{{RelativePath: `a\x`}} }},
		{"duplicate paths", func(v *AssetVersionInput) { v.Files = []AssetFileInput{{RelativePath: "x"}, {RelativePath: "x"}} }},
		{"invalid hash", func(v *AssetVersionInput) { v.Files = []AssetFileInput{{RelativePath: "x", SHA256: "not-a-hash"}} }},
		{"negative size", func(v *AssetVersionInput) {
			n := int64(-1)
			v.Files = []AssetFileInput{{RelativePath: "x", SizeBytes: &n}}
		}},
		{"metric lacks protocol", func(v *AssetVersionInput) { v.Metadata.Metrics = map[string]float64{"map": 0.8} }},
		{"infinite metric", func(v *AssetVersionInput) {
			v.Metadata.Metrics = map[string]float64{"map": math.Inf(1)}
			v.Metadata.EvaluationContext = "test"
		}},
		{"signed URL", func(v *AssetVersionInput) {
			v.Locations = []AssetLocationInput{{Kind: "external", Path: "https://host/data?token=secret"}}
		}},
		{"external ref", func(v *AssetVersionInput) {
			v.Locations = []AssetLocationInput{{Kind: "external", ReferenceID: "id", Description: "source"}}
		}},
		{"unbounded manifest", func(v *AssetVersionInput) { v.Files = make([]AssetFileInput, 1001) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := valid()
			c.mutate(&v)
			if err := normalizeAssetVersion(&v); !errors.Is(err, ErrAssetInvalid) {
				t.Fatalf("got %v", err)
			}
		})
	}
}
func TestAssetDecodeRejectsEvidenceAndTrailingInput(t *testing.T) {
	for _, raw := range []string{`{"label":"v1","source_summary":"source","verification_status":"verified"}`, `{"label":"v1","source_summary":"source","metadata":{"approved":true}}`, `{} {}`, `null`} {
		var v AssetVersionInput
		if err := DecodeAssetInput(strings.NewReader(raw), &v); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
func TestAssetCursorScope(t *testing.T) {
	scope := assetScope("ws-a", AssetFilters{Kind: "dataset"}, "assets")
	cursor := writeAssetCursor(assetCursor{Scope: scope, ID: "00000000-0000-0000-0000-000000000001", Time: time.Now()})
	if _, err := readAssetCursor(cursor, scope); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{assetScope("ws-b", AssetFilters{Kind: "dataset"}, "assets"), assetScope("ws-a", AssetFilters{Kind: "model"}, "assets"), assetScope("ws-a", "files")} {
		if _, err := readAssetCursor(cursor, other); !errors.Is(err, ErrAssetInvalid) {
			t.Fatal("cursor escaped its scope")
		}
	}
	for _, raw := range []string{"not-base64", strings.Repeat("x", 4097), writeAssetCursor(assetCursor{Scope: scope})} {
		if _, err := readAssetCursor(raw, scope); !errors.Is(err, ErrAssetInvalid) {
			t.Errorf("accepted bad cursor %q", raw)
		}
	}
}

func TestAssetManifestBindsContentDefinitionAndRequiresEveryReceipt(t *testing.T) {
	size := pgtype.Int8{Int64: 3, Valid: true}
	first, second := dbid.NewV7(), dbid.NewV7()
	files := []db.AssetFile{{ID: first, RelativePath: "b.json", Role: "data", SizeBytes: size, Sha256: assetText(strings.Repeat("a", 64)), ContentType: "application/json"}, {ID: second, RelativePath: "a.json", Role: "annotation", SizeBytes: size, Sha256: assetText(strings.Repeat("b", 64))}}
	receipts := []db.AssetObjectReceipt{{FileID: first, SizeBytes: 3, Sha256: strings.Repeat("a", 64)}, {FileID: second, SizeBytes: 3, Sha256: strings.Repeat("b", 64)}}
	digest, verified, err := assetManifest("dataset", []byte(`{"classes":["dog","cat"],"split":"train"}`), files, receipts)
	if err != nil || !verified || len(digest) != 64 {
		t.Fatalf("manifest %q %v %v", digest, verified, err)
	}
	reordered := []db.AssetFile{files[1], files[0]}
	same, verified, err := assetManifest("dataset", []byte(`{"split":"train","classes":["dog","cat"]}`), reordered, receipts)
	if err != nil || !verified || same != digest {
		t.Fatal("manifest depends on DB/JSON property order")
	}
	different, verified, err := assetManifest("dataset", []byte(`{"classes":["cat","dog"],"split":"train"}`), files, receipts)
	if err != nil || !verified || different == digest {
		t.Fatal("manifest ignored class index mapping")
	}
	for _, mutate := range []func([]db.AssetFile){
		func(f []db.AssetFile) { f[0].RelativePath = "c.json" }, func(f []db.AssetFile) { f[0].Role = "annotation" }, func(f []db.AssetFile) { f[0].ContentType = "text/plain" },
	} {
		copied := append([]db.AssetFile(nil), files...)
		mutate(copied)
		changed, ok, e := assetManifest("dataset", []byte(`{"classes":["dog","cat"],"split":"train"}`), copied, receipts)
		if e != nil || !ok || changed == digest {
			t.Fatal("content definition not bound")
		}
	}
	for _, incomplete := range [][]db.AssetObjectReceipt{receipts[:1], {{FileID: first, SizeBytes: 2, Sha256: strings.Repeat("a", 64)}, receipts[1]}, {{FileID: first, SizeBytes: 3, Sha256: strings.Repeat("a", 64), DetachedAt: transferTime(time.Now())}, receipts[1]}} {
		hash, ok, e := assetManifest("dataset", []byte(`{}`), files, incomplete)
		if e != nil || ok || hash != "" {
			t.Fatal("partial evidence became a full manifest")
		}
	}
}
