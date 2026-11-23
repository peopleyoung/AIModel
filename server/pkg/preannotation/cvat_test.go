package preannotation

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCVATReadbackRejectsMissingBoxesAndChangedFrameMapping(t *testing.T) {
	expected := []ExpectedShape{{Frame: 0, LabelID: 7, Points: [4]float64{10, 20, 30, 40}}}
	task := CVATSnapshot{Frames: []CVATFrame{{Name: "001.jpg", Width: 100, Height: 80}}, Labels: []CVATLabel{{ID: 7, Name: "copper"}}, Shapes: []CVATShape{{Frame: 0, LabelID: 7, Type: "rectangle", Points: []float64{10, 20, 30, 40}}}}
	if err := VerifyCVAT(task, []Item{{Filename: "001.jpg", Width: 100, Height: 80}}, expected); err != nil {
		t.Fatal(err)
	}
	task.Shapes = nil
	if err := VerifyCVAT(task, []Item{{Filename: "001.jpg", Width: 100, Height: 80}}, expected); err == nil {
		t.Fatal("missing annotation accepted")
	}
	task.Frames[0].Name = "002.jpg"
	if err := VerifyCVAT(task, []Item{{Filename: "001.jpg", Width: 100, Height: 80}}, nil); err == nil {
		t.Fatal("wrong frame accepted")
	}
}

func TestCVATPollUsesPersistedRequestIDAndNoWrites(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Query().Get("rq_id") != "import-fixed" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			http.Error(w, "wrong request", 400)
			return
		}
		if r.Header.Get("Authorization") != "Token fixture" {
			t.Error("missing credential")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"count": 1, "next": nil, "results": []any{map[string]string{"id": "import-fixed", "status": "finished"}}})
	}))
	defer srv.Close()
	client, err := NewCVATClient(srv.URL, "fixture", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	status, err := client.ImportStatus(context.Background(), "import-fixed")
	if err != nil || status != "finished" {
		t.Fatalf("poll failed: %s %v", status, err)
	}
}

func TestCVATSubmitImportUsesMultipartAndPersistsRequestIdentity(t *testing.T) {
	const requestID = "import-task-391-fixed"
	var imported map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/api/tasks/391/annotations" {
			t.Errorf("unexpected import request: %s %s", r.Method, r.URL)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		if r.URL.Query().Get("format") != "COCO 1.0" || r.URL.Query().Get("rq_id") != requestID {
			t.Errorf("unexpected import identity: %s", r.URL.RawQuery)
			http.Error(w, "missing import identity", http.StatusBadRequest)
			return
		}
		if r.Header.Get("Authorization") != "Token fixture" {
			t.Error("missing credential")
		}
		mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "multipart/form-data" {
			t.Errorf("expected multipart import, got %q (%v)", mediaType, err)
			http.Error(w, "wrong content type", http.StatusBadRequest)
			return
		}
		reader := multipart.NewReader(r.Body, params["boundary"])
		part, err := reader.NextPart()
		if err != nil || part.FormName() != "annotation_file" || part.FileName() != "preannotations.json" {
			t.Errorf("unexpected upload part: part=%v err=%v", part, err)
			http.Error(w, "wrong upload part", http.StatusBadRequest)
			return
		}
		data, err := io.ReadAll(part)
		if err != nil || json.Unmarshal(data, &imported) != nil {
			t.Errorf("invalid COCO payload: %v", err)
			http.Error(w, "invalid payload", http.StatusBadRequest)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = json.NewEncoder(w).Encode(map[string]string{"rq_id": requestID})
	}))
	defer srv.Close()
	client, err := NewCVATClient(srv.URL, "fixture", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	flow := Workflow{Items: []Item{{Filename: "001.jpg", Frame: 0, Width: 100, Height: 80, Annotations: []Box{{Label: "copper", X1: 10, Y1: 20, X2: 30, Y2: 40}}}}}
	labels := []CVATLabel{{ID: 7, Name: "copper"}}
	if err := client.SubmitImport(context.Background(), "391", requestID, flow, labels); err != nil {
		t.Fatal(err)
	}
	images, ok := imported["images"].([]any)
	if !ok || len(images) != 1 {
		t.Fatalf("import did not preserve frame filename: %#v", imported["images"])
	}
	image, ok := images[0].(map[string]any)
	if !ok || image["file_name"] != "001.jpg" {
		t.Fatalf("import did not preserve frame filename: %#v", images[0])
	}
	annotations, ok := imported["annotations"].([]any)
	if !ok || len(annotations) != 1 {
		t.Fatalf("import annotation missing: %#v", imported["annotations"])
	}
	annotation, ok := annotations[0].(map[string]any)
	if !ok || annotation["image_id"] != float64(1) || annotation["category_id"] != float64(7) {
		t.Fatalf("unexpected COCO frame/label mapping: %#v", annotation)
	}
	if _, ok := annotation["segmentation"]; !ok {
		t.Fatal("COCO rectangle omitted required segmentation field")
	}
}
