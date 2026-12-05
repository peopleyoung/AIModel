package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestEmbedValidatesAndOrdersVectors(t *testing.T) {
	for _, tt := range []struct {
		name      string
		data      string
		dimension int
		ok        bool
	}{
		{"out of order", `[{"index":1,"embedding":[3,4]},{"index":0,"embedding":[1,2]}]`, 2, true},
		{"duplicate", `[{"index":0,"embedding":[1,2]},{"index":0,"embedding":[3,4]}]`, 0, false},
		{"missing index", `[{"embedding":[1,2]},{"index":1,"embedding":[3,4]}]`, 0, false},
		{"missing vector", `[{"index":0,"embedding":[1,2]}]`, 0, false},
		{"different dimensions", `[{"index":0,"embedding":[1,2]},{"index":1,"embedding":[3]}]`, 0, false},
		{"changed dimension", `[{"index":0,"embedding":[1,2]},{"index":1,"embedding":[3,4]}]`, 4, false},
		{"null value", `[{"index":0,"embedding":[1,null]},{"index":1,"embedding":[3,4]}]`, 0, false},
		{"nonfinite value", `[{"index":0,"embedding":[1,2e999]},{"index":1,"embedding":[3,4]}]`, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Model string
					Input []string
				}
				err := json.NewDecoder(r.Body).Decode(&request)
				if r.URL.Path != "/v1/embeddings" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fixture-key" ||
					err != nil || request.Model != "fixture-embedding" || !reflect.DeepEqual(request.Input, []string{"image", "dataset"}) {
					t.Error("incorrect embedding request")
					w.WriteHeader(400)
					return
				}
				fmt.Fprintf(w, `{"data":%s}`, tt.data)
			}))
			defer server.Close()
			client := New(Config{BaseURL: server.URL + "/v1", DefaultModel: "fixture-embedding", APIKey: "fixture-key"})
			got, err := client.Embed(context.Background(), []string{"image", "dataset"}, tt.dimension)
			if tt.ok {
				if err != nil || !reflect.DeepEqual(got, [][]float64{{1, 2}, {3, 4}}) {
					t.Fatalf("got %v, %v", got, err)
				}
			} else if err != ErrInvalidEmbedding {
				t.Fatalf("invalid vectors returned %v, %v", got, err)
			}
		})
	}
}
