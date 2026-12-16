// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  binaryMaskToCocoRLE,
  binaryMaskToPolygon,
  cocoRLEToBinaryMask,
  decodeCocoRLE,
  encodeCocoRLE,
  polygonArea,
  polygonsToBinaryMask,
  safeRandomUUID,
} from "./rle";

describe("COCO RLE & polygon/mask conversions", () => {
  it("round-trips COCO LEB128 RLE identically to server Go encoder", () => {
    const runs = [24, 2, 8, 2, 64];
    const encoded = encodeCocoRLE(runs);
    expect(decodeCocoRLE(encoded)).toEqual(runs);
  });

  it("converts binary mask <-> COCO RLE with exact area and bbox", () => {
    const width = 10;
    const height = 10;
    const mask = new Uint8Array(width * height);
    for (let y = 4; y <= 5; y++) {
      for (let x = 2; x <= 3; x++) {
        mask[y * width + x] = 1;
      }
    }
    const { counts, area, bbox } = binaryMaskToCocoRLE(mask, width, height);
    expect(area).toBe(4);
    expect(bbox).toEqual([2, 4, 2, 2]);
    const restored = cocoRLEToBinaryMask(counts, width, height);
    expect(Array.from(restored)).toEqual(Array.from(mask));
  });

  it("converts polygon -> binary mask -> contour polygon", () => {
    const square: [number, number][] = [
      [10, 10],
      [30, 10],
      [30, 30],
      [10, 30],
    ];
    expect(polygonArea(square)).toBe(400);
    const mask = polygonsToBinaryMask([square], 50, 50);
    const { area } = binaryMaskToCocoRLE(mask, 50, 50);
    expect(area).toBe(400);
    const contour = binaryMaskToPolygon(mask, 50, 50, 1.0);
    expect(contour.length).toBeGreaterThanOrEqual(4);
  });

  it("generates a valid v4 UUID even when crypto.randomUUID is unavailable (HTTP LAN origin)", () => {
    const orig = Object.getOwnPropertyDescriptor(globalThis, "crypto");
    Object.defineProperty(globalThis, "crypto", {
      configurable: true,
      value: { getRandomValues: (arr: Uint8Array) => globalThis.crypto ? arr.fill(0xab) : arr },
    });
    try {
      const id = safeRandomUUID();
      expect(id).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
    } finally {
      if (orig) Object.defineProperty(globalThis, "crypto", orig);
    }
  });
});
