/**
 * Pure geometry and COCO compressed RLE utilities shared across Web and Desktop
 * annotation workbenches. Encoding is byte-for-byte identical to Go's
 * server/pkg/annotation.EncodeCocoRLE / DecodeCocoRLE.
 */

export const INLINE_RLE_MAX_BYTES = 64 * 1024;

/**
 * Generates an RFC 4122 v4 UUID safely even on non-HTTPS LAN origins
 * (e.g. http://172.16.66.249:23000) where `crypto.randomUUID` is undefined.
 */
export function safeRandomUUID(): string {
  const c = globalThis.crypto;
  if (c && typeof c.randomUUID === "function") {
    return c.randomUUID();
  }
  const bytes = new Uint8Array(16);
  if (c && typeof c.getRandomValues === "function") {
    c.getRandomValues(bytes);
  } else {
    for (let i = 0; i < 16; i++) bytes[i] = Math.floor(Math.random() * 256);
  }
  bytes[6] = (bytes[6]! & 0x0f) | 0x40;
  bytes[8] = (bytes[8]! & 0x3f) | 0x80;
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

/** Encode uncompressed column-major run lengths (starting with 0s) into COCO LEB128 ASCII. */
export function encodeCocoRLE(runs: readonly number[]): string {
  const chars: string[] = [];
  for (let i = 0; i < runs.length; i++) {
    let x = runs[i]!;
    if (i > 2) x -= runs[i - 2]!;
    let more = true;
    while (more) {
      let c = x & 0x1f;
      x >>= 5;
      more = (c & 0x10) !== 0 ? x !== -1 : x !== 0;
      if (more) c |= 0x20;
      chars.push(String.fromCharCode(c + 48));
    }
  }
  return chars.join("");
}

/** Decode COCO LEB128 ASCII into uncompressed column-major run lengths (starting with 0s). */
export function decodeCocoRLE(counts: string): number[] {
  const runs: number[] = [];
  let p = 0;
  while (p < counts.length) {
    let x = 0;
    let k = 0;
    let more = true;
    while (more) {
      if (p >= counts.length) throw new Error("Truncated COCO RLE stream");
      const b = counts.charCodeAt(p) - 48;
      if (b < 0 || b > 63) throw new Error("Invalid COCO RLE character");
      x |= (b & 0x1f) << (5 * k);
      more = (b & 0x20) !== 0;
      p++;
      k++;
      if (!more && (b & 0x10) !== 0) {
        x |= -1 << (5 * k);
      }
      if (k > 10) throw new Error("COCO RLE varint overflow");
    }
    if (runs.length > 2) x += runs[runs.length - 2]!;
    runs.push(x);
  }
  return runs;
}

/** Convert a row-major binary mask (Uint8Array of 0/1, length width*height) to COCO RLE. */
export function binaryMaskToCocoRLE(mask: Uint8Array, width: number, height: number): { counts: string; area: number; bbox: [number, number, number, number] } {
  const runs: number[] = [];
  let current = 0;
  let runLen = 0;
  let area = 0;
  let minX = width;
  let minY = height;
  let maxX = -1;
  let maxY = -1;

  for (let x = 0; x < width; x++) {
    for (let y = 0; y < height; y++) {
      const val = mask[y * width + x] ? 1 : 0;
      if (val === 1) {
        area++;
        if (x < minX) minX = x;
        if (x > maxX) maxX = x;
        if (y < minY) minY = y;
        if (y > maxY) maxY = y;
      }
      if (val === current) {
        runLen++;
      } else {
        runs.push(runLen);
        current = val;
        runLen = 1;
      }
    }
  }
  runs.push(runLen);
  const bbox: [number, number, number, number] =
    area > 0 ? [minX, minY, maxX - minX + 1, maxY - minY + 1] : [0, 0, 0, 0];
  return { counts: encodeCocoRLE(runs), area, bbox };
}

/** Decode COCO RLE back to a row-major binary mask (Uint8Array of 0/1, length width*height). */
export function cocoRLEToBinaryMask(counts: string, width: number, height: number): Uint8Array {
  const runs = decodeCocoRLE(counts);
  const mask = new Uint8Array(width * height);
  let pos = 0;
  for (let i = 0; i < runs.length; i++) {
    const len = runs[i]!;
    if (i % 2 === 1) {
      for (let k = 0; k < len; k++) {
        const idx = pos + k;
        const x = Math.floor(idx / height);
        const y = idx % height;
        if (x >= 0 && x < width && y >= 0 && y < height) {
          mask[y * width + x] = 1;
        }
      }
    }
    pos += len;
  }
  return mask;
}

/** Rasterize one or more polygon rings into a row-major binary mask using scanline fill. */
export function polygonsToBinaryMask(polygons: readonly [number, number][][], width: number, height: number): Uint8Array {
  const mask = new Uint8Array(width * height);
  for (const ring of polygons) {
    if (ring.length < 3) continue;
    let minY = height;
    let maxY = 0;
    for (const [, py] of ring) {
      if (py < minY) minY = py;
      if (py > maxY) maxY = py;
    }
    const yStart = Math.max(0, Math.floor(minY));
    const yEnd = Math.min(height - 1, Math.ceil(maxY));
    for (let y = yStart; y <= yEnd; y++) {
      const sy = y + 0.5;
      const intersections: number[] = [];
      for (let i = 0, j = ring.length - 1; i < ring.length; j = i++) {
        const [xi, yi] = ring[i]!;
        const [xj, yj] = ring[j]!;
        if ((yi > sy) !== (yj > sy)) {
          const ix = xi + ((sy - yi) * (xj - xi)) / (yj - yi);
          intersections.push(ix);
        }
      }
      intersections.sort((a, b) => a - b);
      for (let k = 0; k + 1 < intersections.length; k += 2) {
        const xStart = Math.max(0, Math.floor(intersections[k]!));
        const xEnd = Math.min(width - 1, Math.ceil(intersections[k + 1]!) - 1);
        for (let x = xStart; x <= xEnd; x++) {
          mask[y * width + x] = 1;
        }
      }
    }
  }
  return mask;
}

/** Extract an approximate outer contour polygon from a binary mask using Moore-neighbor boundary tracing + Douglas-Peucker simplification. */
export function binaryMaskToPolygon(mask: Uint8Array, width: number, height: number, epsilon = 1.5): [number, number][] {
  // Find topmost-leftmost foreground pixel.
  let startX = -1;
  let startY = -1;
  outer: for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      if (mask[y * width + x]) {
        startX = x;
        startY = y;
        break outer;
      }
    }
  }
  if (startX === -1) return [];

  const dirs: readonly [number, number][] = [
    [1, 0],
    [1, 1],
    [0, 1],
    [-1, 1],
    [-1, 0],
    [-1, -1],
    [0, -1],
    [1, -1],
  ];
  const at = (x: number, y: number) => x >= 0 && x < width && y >= 0 && y < height && mask[y * width + x] === 1;

  const boundary: [number, number][] = [[startX, startY]];
  let cx = startX;
  let cy = startY;
  let backDir = 6; // entered from top (0,-1)
  const maxSteps = Math.min(width * height * 2, 100000);

  for (let step = 0; step < maxSteps; step++) {
    let found = false;
    for (let i = 0; i < 8; i++) {
      const d = (backDir + 1 + i) % 8;
      const nx = cx + dirs[d]![0];
      const ny = cy + dirs[d]![1];
      if (at(nx, ny)) {
        cx = nx;
        cy = ny;
        backDir = (d + 4) % 8;
        if (cx === startX && cy === startY) {
          found = true;
          step = maxSteps;
          break;
        }
        boundary.push([cx, cy]);
        found = true;
        break;
      }
    }
    if (!found) break;
  }

  if (boundary.length < 3) {
    return [
      [startX, startY],
      [Math.min(width, startX + 1), startY],
      [Math.min(width, startX + 1), Math.min(height, startY + 1)],
      [startX, Math.min(height, startY + 1)],
    ];
  }
  const simplified = douglasPeucker(boundary, epsilon);
  return simplified.length >= 3 ? simplified : boundary.slice(0, Math.min(boundary.length, 64));
}

function douglasPeucker(pts: readonly [number, number][], eps: number): [number, number][] {
  if (pts.length <= 3) return [...pts];
  let maxDist = 0;
  let index = 0;
  const first = pts[0]!;
  const last = pts[pts.length - 1]!;
  for (let i = 1; i < pts.length - 1; i++) {
    const d = pointLineDistance(pts[i]!, first, last);
    if (d > maxDist) {
      maxDist = d;
      index = i;
    }
  }
  if (maxDist > eps) {
    const left = douglasPeucker(pts.slice(0, index + 1), eps);
    const right = douglasPeucker(pts.slice(index), eps);
    return [...left.slice(0, -1), ...right];
  }
  return [first, last];
}

function pointLineDistance(p: [number, number], a: [number, number], b: [number, number]): number {
  const dx = b[0] - a[0];
  const dy = b[1] - a[1];
  const lenSq = dx * dx + dy * dy;
  if (lenSq === 0) return Math.hypot(p[0] - a[0], p[1] - a[1]);
  const num = Math.abs(dy * p[0] - dx * p[1] + b[0] * a[1] - b[1] * a[0]);
  return num / Math.sqrt(lenSq);
}

export function polygonArea(ring: readonly [number, number][]): number {
  if (ring.length < 3) return 0;
  let sum = 0;
  for (let i = 0; i < ring.length; i++) {
    const j = (i + 1) % ring.length;
    sum += ring[i]![0] * ring[j]![1] - ring[j]![0] * ring[i]![1];
  }
  return Math.abs(sum) * 0.5;
}

export function bboxFromPolygons(polygons: readonly [number, number][][]): [number, number, number, number] {
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const ring of polygons) {
    for (const [x, y] of ring) {
      if (x < minX) minX = x;
      if (y < minY) minY = y;
      if (x > maxX) maxX = x;
      if (y > maxY) maxY = y;
    }
  }
  if (!Number.isFinite(minX)) return [0, 0, 0, 0];
  return [minX, minY, maxX - minX, maxY - minY];
}
