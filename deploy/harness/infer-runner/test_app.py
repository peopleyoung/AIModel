import unittest

import numpy as np

from app import InferOptions, _decode_yolo_onnx, _mask_polygon, _ordered_contour


class InferRunnerDecoderTests(unittest.TestCase):
    def setUp(self):
        self.options = InferOptions(confidence_threshold=0.1, iou_threshold=0.5, max_detections=10)

    def test_end_to_end_detection(self):
        outputs = [np.asarray([[10, 20, 50, 80, 0.9, 1]], dtype=np.float32)]
        result = _decode_yolo_onnx(outputs, 100, 100, 1, 0, 0, ["a", "b"], self.options)
        self.assertEqual(result[0]["class_id"], 1)
        self.assertEqual(result[0]["bbox"], [10.0, 20.0, 40.0, 60.0])

    def test_transposed_detection(self):
        pred = np.asarray([[50], [50], [20], [20], [0.8], [0.2]], dtype=np.float32)
        result = _decode_yolo_onnx([pred], 100, 100, 1, 0, 0, ["a", "b"], self.options)
        self.assertEqual(result[0]["class_id"], 0)

    def test_segmentation_removes_mask_coefficients_from_class_count(self):
        pred = np.zeros((1, 4 + 2 + 32, 1), dtype=np.float32)
        pred[0, :4, 0] = [32, 32, 32, 32]
        pred[0, 4, 0] = 0.9
        pred[0, 5, 0] = 0.1
        pred[0, 6:, 0] = 10
        proto = np.ones((1, 32, 8, 8), dtype=np.float32)
        result = _decode_yolo_onnx([pred, proto], 64, 64, 1, 0, 0, ["a", "b"], self.options, "yolo_seg")
        self.assertEqual(len(result), 1)
        self.assertEqual(result[0]["geometry"], "polygon")
        self.assertTrue(all(value >= 0 and value <= 64 for value in result[0]["polygons"][0]))

    def test_invalid_segmentation_output_is_rejected(self):
        with self.assertRaises(ValueError):
            _decode_yolo_onnx([np.zeros((1, 6, 1)), np.zeros((1, 16, 8, 8))], 64, 64, 1, 0, 0, ["a", "b"], self.options, "yolo_seg")

    def test_no_classes_keeps_yolov8_class_zero(self):
        pred = np.zeros((6, 1), dtype=np.float32)
        pred[:, 0] = [32, 32, 20, 20, 0.95, 0.01]
        result = _decode_yolo_onnx([pred], 64, 64, 1, 0, 0, [], self.options)
        self.assertEqual(result[0]["class_id"], 0)

    def test_nonfinite_output_is_rejected(self):
        with self.assertRaises(ValueError):
            _decode_yolo_onnx([np.asarray([[1, 2, 3, 4, np.inf, 0]], dtype=np.float32)], 64, 64, 1, 0, 0, ["a"], self.options)

    def test_segmentation_mask_is_cropped_to_box(self):
        pred = np.zeros((1, 4 + 1 + 32, 1), dtype=np.float32)
        pred[0, :4, 0] = [32, 32, 16, 16]
        pred[0, 4, 0] = 0.95
        pred[0, 5:, 0] = 10
        proto = np.ones((1, 32, 8, 8), dtype=np.float32)
        result = _decode_yolo_onnx([pred, proto], 64, 64, 1, 0, 0, ["a"], self.options, "yolo_seg", 64)
        points = result[0]["polygons"][0]
        self.assertTrue(all(24 <= value <= 40 for value in points))

    def test_no_classes_row_major_large_prediction_is_not_transposed(self):
        pred = np.zeros((8400, 84), dtype=np.float32)
        pred[0, :4] = [32, 32, 20, 20]
        pred[0, 4] = 0.9
        result = _decode_yolo_onnx([pred], 64, 64, 1, 0, 0, [], self.options)
        self.assertEqual(result[0]["class_id"], 0)

    def test_no_classes_row_major_small_prediction_is_not_transposed(self):
        pred = np.zeros((20, 7), dtype=np.float32)
        pred[0, :4] = [32, 32, 20, 20]
        pred[0, 4:] = [0.8, 0.1, 0.05]
        result = _decode_yolo_onnx([pred], 64, 64, 1, 0, 0, [], self.options)
        self.assertEqual(result[0]["class_id"], 0)

    def test_non_square_letterbox_points_return_original_pixels(self):
        pred = np.zeros((1, 4 + 1 + 32, 1), dtype=np.float32)
        pred[0, :4, 0] = [320, 320, 256, 256]
        pred[0, 4, 0] = 0.9
        pred[0, 5:, 0] = 10
        proto = np.ones((1, 32, 8, 8), dtype=np.float32)
        result = _decode_yolo_onnx([pred, proto], 320, 160, 2, 0, 160, ["a"], self.options, "yolo_seg", 640)
        points = result[0]["polygons"][0]
        self.assertTrue(all(0 <= points[index] <= 320 for index in range(0, len(points), 2)))
        self.assertTrue(all(0 <= points[index] <= 160 for index in range(1, len(points), 2)))

    def test_largest_contour_keeps_concave_target_and_ignores_island(self):
        mask = np.zeros((24, 24), dtype=bool)
        mask[1, 1] = True
        mask[8:20, 8:20] = True
        mask[12:20, 12:16] = False
        contour = _ordered_contour(mask)
        self.assertGreater(len(contour), 4)
        self.assertGreaterEqual(min(point[0] for point in contour), 8)
        self.assertGreaterEqual(min(point[1] for point in contour), 8)


if __name__ == "__main__":
    unittest.main()
