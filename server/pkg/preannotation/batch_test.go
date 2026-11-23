package preannotation

import "testing"

func TestTilesCoverOriginalWithoutUpscalingAndSubmissionMapsCoordinates(t *testing.T) {
	regions, err := PlanRegions(5120, 5120, 2048, 256)
	if err != nil || len(regions) != 9 || !coversImage(5120, 5120, regions) {
		t.Fatalf("expected nine overlapping native-resolution crops: %v %v", regions, err)
	}
	assignment := Assignment{Region: Region{X: 1792, Y: 1792, Width: 2048, Height: 2048}, Labels: []string{"copper", "dirt"}}
	result := Result{Status: ItemDetected, Boxes: []Box{{Label: "copper", X1: 10, Y1: 20, X2: 50, Y2: 80}}}
	boxes, err := assignment.ValidateResult(result)
	if err != nil || len(boxes) != 1 || boxes[0].X1 != 1802 || boxes[0].Y2 != 1872 {
		t.Fatalf("crop result did not map into source coordinates: %+v %v", boxes, err)
	}
	result.Boxes[0].X2 = 2049
	if _, err := assignment.ValidateResult(result); err == nil {
		t.Fatal("out of crop coordinates accepted")
	}
	if _, err := assignment.ValidateResult(Result{Status: ItemUnread}); err == nil {
		t.Fatal("unread crop accepted as a finished visual observation")
	}
}

func TestAggregateRequiresEveryCropAndKeepsUncertainty(t *testing.T) {
	item := Item{Width: 100, Height: 100}
	observations := []Observation{{Region: Region{Width: 60, Height: 100}, Result: Result{Status: ItemDetected, Boxes: []Box{{Label: "copper", X1: 45, Y1: 10, X2: 55, Y2: 20}}}}, {Region: Region{X: 40, Width: 60, Height: 100}, Result: Result{Status: ItemNeedsReview, Boxes: []Box{{Label: "copper", X1: 5, Y1: 10, X2: 15, Y2: 20}}}}}
	if _, err := Aggregate(item, []string{"copper"}, observations[:1]); err == nil {
		t.Fatal("partial crop coverage completed image")
	}
	got, err := Aggregate(item, []string{"copper"}, observations)
	if err != nil || got.Status != ItemNeedsReview || len(got.Annotations) != 1 || got.Annotations[0].X1 != 45 {
		t.Fatalf("bad merged result: %+v %v", got, err)
	}
}
