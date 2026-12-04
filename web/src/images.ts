import * as l10n from "./i18n";
// Preparing images the user sends to an agent (architecture.md §17,
// 「从客户端发图片」). Two ways out:
//
//   compressImage(file, backend, limits)
//                         the default: fit long edge into Core's maxDimensionPx,
//                         JPEG (PNG when transparent), under Core's maxCompressedBytes
//                         so the sealed envelope fits in one 1 MiB command.
//   prepareOriginal(file, maxOriginalBytes, backend?)
//                         "send original": original pixels and quality for
//                         PNG/JPEG/WebP/GIF, up to Core's max_original_bytes.
//
// Both turn the image upright by its EXIF orientation and remove metadata
// (location, camera, XMP, text chunks) before anything leaves the device.
//
// Byte-level API (pure, no DOM):
//   sniffFormat(bytes): ImageFormat
//   readOrientation(bytes): number                      1..8, 1 when absent
//   stripMetadata(bytes, format): Uint8Array            throws ImageError
//   imageSize(bytes, format): { width, height }         stored size, before orientation
//   rotateJpegLossless(bytes, orientation): Uint8Array | undefined
//   orientationMatrix(orientation, w, h): canvas transform for drawing upright
//
// Browser API (canvas; takes an optional ImageBackend so tests can fake it):
//   compressImage(file, backend?): Promise<PreparedImage>
//   prepareOriginal(file, backend?): Promise<OriginalImage>
//
// Every refusal is an ImageError whose message is shown to the user as is.

import { ImageError } from "./imagecodec/error";
import { rotateJpegLossless } from "./imagecodec/jpeg";
import { imageSize, readOrientation, sniffFormat, stripMetadata, type ImageFormat, type PassthroughFormat } from "./imagecodec/metadata";

export { ImageError, type ImageErrorCode } from "./imagecodec/error";
export { rotateJpegLossless } from "./imagecodec/jpeg";
export { imageSize, readOrientation, sniffFormat, stripMetadata, type ImageFormat, type PassthroughFormat } from "./imagecodec/metadata";

/**
 * Largest canvas re-encoded at original size. iOS Safari refuses canvases
 * over 16 Mi pixels (4096 x 4096); larger originals have to be sent compressed.
 */
export const MAX_CANVAS_PIXELS = 4096 * 4096;

export interface PreparedImage {
  bytes: Uint8Array;
  format: "jpeg" | "png";
  /** Size as displayed, orientation applied. */
  width: number;
  height: number;
}

export interface OriginalImage {
  bytes: Uint8Array;
  format: PassthroughFormat;
  width: number;
  height: number;
  /** True when the pixels went through a canvas instead of being kept as sent. */
  reencoded: boolean;
}

// ------------------------------------------------------------ bytes

/**
 * The canvas transform [a, b, c, d, e, f] that draws a w x h image stored
 * with the given EXIF orientation upright. For orientations 5..8 the canvas
 * must be h x w.
 */
export function orientationMatrix(orientation: number, w: number, h: number): [number, number, number, number, number, number] {
  switch (orientation) {
    case 2:
      return [-1, 0, 0, 1, w, 0];
    case 3:
      return [-1, 0, 0, -1, w, h];
    case 4:
      return [1, 0, 0, -1, 0, h];
    case 5:
      return [0, 1, 1, 0, 0, 0];
    case 6:
      return [0, 1, -1, 0, h, 0];
    case 7:
      return [0, -1, -1, 0, h, w];
    case 8:
      return [0, -1, 1, 0, 0, w];
    default:
      return [1, 0, 0, 1, 0, 0];
  }
}

// ------------------------------------------------------------ canvas

/** A decoded image, as createImageBitmap returns it. */
export interface DecodedImage {
  readonly width: number;
  readonly height: number;
  close(): void;
}

/** A drawn canvas ready to encode. */
export interface Surface {
  readonly width: number;
  readonly height: number;
  /** Whether any pixel is not fully opaque. */
  hasAlpha(): boolean;
  encode(type: "image/jpeg" | "image/png", quality?: number): Promise<Uint8Array>;
}

/** The DOM parts compressImage and prepareOriginal use; replaceable in tests. */
export interface ImageBackend {
  decode(data: Blob): Promise<DecodedImage>;
  /**
   * Draws img scaled to w x h, then turned upright by orientation; the
   * surface is h x w for orientations 5..8. With flattenOnWhite the canvas is
   * filled white first, so transparent pixels come out white (a JPEG has no alpha).
   */
  draw(img: DecodedImage, orientation: number, w: number, h: number, flattenOnWhite?: boolean): Surface;
}

type Canvas = OffscreenCanvas | HTMLCanvasElement;

function newCanvas(w: number, h: number): Canvas {
  if (typeof OffscreenCanvas !== "undefined") return new OffscreenCanvas(w, h);
  const c = document.createElement("canvas");
  c.width = w;
  c.height = h;
  return c;
}

async function canvasBytes(c: Canvas, type: string, quality?: number): Promise<Uint8Array> {
  const blob =
    c instanceof HTMLCanvasElement
      ? await new Promise<Blob | null>((resolve) => c.toBlob(resolve, type, quality))
      : await c.convertToBlob({ type, quality });
  // Browsers fall back to PNG for types they cannot write, and give null
  // for canvases too large to encode.
  if (!blob || blob.type !== type) throw new ImageError("decode_failed", `canvas did not encode ${type}`);
  return new Uint8Array(await blob.arrayBuffer());
}

export const browserBackend: ImageBackend = {
  async decode(data) {
    try {
      return await createImageBitmap(data, { imageOrientation: "from-image" });
    } catch (e) {
      throw new ImageError("decode_failed", `createImageBitmap: ${e}`);
    }
  },
  draw(img, orientation, w, h, flattenOnWhite = false) {
    const turned = orientation >= 5;
    const canvas = newCanvas(turned ? h : w, turned ? w : h);
    const ctx = canvas.getContext("2d") as CanvasRenderingContext2D | OffscreenCanvasRenderingContext2D | null;
    if (!ctx) throw new ImageError("decode_failed", "no 2d canvas context");
    ctx.imageSmoothingQuality = "high";
    if (flattenOnWhite) {
      ctx.fillStyle = "#fff";
      ctx.fillRect(0, 0, canvas.width, canvas.height);
    }
    ctx.setTransform(...orientationMatrix(orientation, w, h));
    ctx.drawImage(img as ImageBitmap, 0, 0, w, h);
    return {
      width: canvas.width,
      height: canvas.height,
      hasAlpha() {
        const px = ctx.getImageData(0, 0, canvas.width, canvas.height).data;
        for (let i = 3; i < px.length; i += 4) if (px[i] < 255) return true;
        return false;
      },
      encode: (type, quality) => canvasBytes(canvas, type, quality),
    };
  },
};

/**
 * What to hand the browser's decoder, and which orientation to apply on
 * top. For formats we can parse, metadata is stripped first and the
 * orientation applied by us, so the result does not depend on whether a
 * browser honours EXIF in PNG or WebP. Other formats (HEIC, AVIF) go in
 * as they are and the browser applies what it knows.
 */
function decodeSource(bytes: Uint8Array, format: ImageFormat): { blob: Blob; orientation: number } {
  if (format === "jpeg" || format === "png" || format === "webp" || format === "gif") {
    try {
      const stripped = stripMetadata(bytes, format);
      return { blob: new Blob([stripped as Uint8Array<ArrayBuffer>]), orientation: readOrientation(bytes) };
    } catch {
      // Something browsers may still decode; let them apply the orientation.
    }
  }
  return { blob: new Blob([bytes as Uint8Array<ArrayBuffer>]), orientation: 1 };
}

/** Most pixels handed to the browser's decoder: its bitmap takes four
 * bytes each, whatever the file's size. */
export const MAX_DECODE_PIXELS = 64 * 1024 * 1024;

/** Refuses, from the header alone, an image too large to decode here. */
function checkDecodable(bytes: Uint8Array, format: ImageFormat) {
  if (format !== "jpeg" && format !== "png" && format !== "webp" && format !== "gif") return;
  let size;
  try {
    size = imageSize(bytes, format);
  } catch {
    return; // the decoder decides
  }
  if (size.width * size.height > MAX_DECODE_PIXELS) throw new ImageError("too_large", `${size.width}x${size.height}`, l10n.t("image.image_dimensions_are_too_large"), "dimensions");
}

async function readBlob(file: Blob): Promise<Uint8Array> {
  return new Uint8Array(await file.arrayBuffer());
}

export interface CompressLimits {
  maxSourceReadBytes: number;
  maxDimensionPx: number;
  maxCompressedBytes: number;
  jpegQualities: readonly number[];
  shrinkPercent: number;
  minDimensionPx: number;
  transparentJpegFallback: boolean;
}

export interface OriginalLimits {
  maxSourceReadBytes: number;
  maxOriginalBytes: number;
  reencodeJpegQuality: number;
}

/**
 * The default way to send: decode, turn upright, fit the long edge into
 * Core-supplied maxDimensionPx, and encode as PNG when any pixel is transparent,
 * JPEG otherwise. At the initial size JPEG tries Core's quality ladder once
 * (PNG skips quality steps), then both shrink at fixed lowest quality by
 * shrinkPercent down to minDimensionPx. A transparent PNG still over budget at
 * minDimensionPx falls back (transparentJpegFallback) to a JPEG flattened on
 * white that runs the whole quality ladder at that size. Refuses with
 * compressed_too_large if the budget still cannot be met. Canvas output has no
 * metadata. Policy values are clamped like the native shells do: qualities to
 * 1..100, maxDimensionPx <= 0 means no limit.
 */
export async function compressImage(
  file: Blob,
  backend: ImageBackend,
  limits: CompressLimits,
): Promise<PreparedImage> {
  if (limits.maxSourceReadBytes > 0 && file.size > limits.maxSourceReadBytes) {
    throw new ImageError("too_large", `${file.size} bytes`, l10n.t("image.image_dimensions_are_too_large"), "dimensions");
  }
  const maxEdge = limits.maxDimensionPx;
  const maxBytes = limits.maxCompressedBytes;
  const bytes = await readBlob(file);
  const format = sniffFormat(bytes);
  checkDecodable(bytes, format);
  const { blob, orientation } = decodeSource(bytes, format);
  const img = await backend.decode(blob);
  try {
    const initLong = Math.max(img.width, img.height);
    const scale = maxEdge > 0 ? Math.min(1, maxEdge / initLong) : 1;
    let w = Math.max(1, Math.round(img.width * scale));
    let h = Math.max(1, Math.round(img.height * scale));
    const qualities = (limits.jpegQualities.length > 0 ? limits.jpegQualities : [85]).map((q) => Math.min(100, Math.max(1, q)) / 100);
    const lowestQuality = qualities[qualities.length - 1];
    const minDim = Math.max(1, limits.minDimensionPx);
    const shrinkPct = limits.shrinkPercent > 0 && limits.shrinkPercent < 100 ? limits.shrinkPercent : 80;

    let surface = backend.draw(img, orientation, w, h);
    // JPEG has no alpha channel; skip reading back its pixels.
    const transparent = format !== "jpeg" && surface.hasAlpha();
    if (transparent) {
      const out = await surface.encode("image/png");
      if (out.length <= maxBytes) {
        return { bytes: out, format: "png", width: surface.width, height: surface.height };
      }
    } else {
      for (const q of qualities) {
        const out = await surface.encode("image/jpeg", q);
        if (out.length <= maxBytes) {
          return { bytes: out, format: "jpeg", width: surface.width, height: surface.height };
        }
      }
    }

    let longSide = Math.max(w, h);
    while (longSide > minDim) {
      let nextLong = Math.max(minDim, Math.floor((longSide * shrinkPct) / 100));
      if (nextLong >= longSide) nextLong = longSide - 1;
      if (img.width >= img.height) {
        w = nextLong;
        h = Math.max(1, Math.round((img.height * nextLong) / img.width));
      } else {
        h = nextLong;
        w = Math.max(1, Math.round((img.width * nextLong) / img.height));
      }
      longSide = Math.max(w, h);
      surface = backend.draw(img, orientation, w, h);
      const out = transparent ? await surface.encode("image/png") : await surface.encode("image/jpeg", lowestQuality);
      if (out.length <= maxBytes) {
        return { bytes: out, format: transparent ? "png" : "jpeg", width: surface.width, height: surface.height };
      }
    }
    if (transparent && limits.transparentJpegFallback) {
      surface = backend.draw(img, orientation, w, h, true);
      for (const q of qualities) {
        const out = await surface.encode("image/jpeg", q);
        if (out.length <= maxBytes) {
          return { bytes: out, format: "jpeg", width: surface.width, height: surface.height };
        }
      }
    }
    throw new ImageError("too_large", "cannot compress under the budget", l10n.t("image.compressed_too_large"), "compressed_too_large");
  } finally {
    img.close();
  }
}

/** Re-encodes at the original size, upright. */
async function reencode(
  backend: ImageBackend,
  bytes: Uint8Array,
  format: ImageFormat,
  mode: "png" | "jpeg" | "auto",
  jpegQuality: number,
  maxOriginalBytes: number,
): Promise<OriginalImage> {
  checkDecodable(bytes, format);
  const { blob, orientation } = decodeSource(bytes, format);
  const img = await backend.decode(blob);
  try {
    if (img.width * img.height > MAX_CANVAS_PIXELS) {
      throw new ImageError("too_large", `${img.width}x${img.height} is over the canvas limit`, l10n.t("image.image_dimensions_are_too_large_send_a_compressed_version"), "dimensions");
    }
    const surface = backend.draw(img, orientation, img.width, img.height);
    const png = mode === "png" || (mode === "auto" && surface.hasAlpha());
    const out = png ? await surface.encode("image/png") : await surface.encode("image/jpeg", jpegQuality);
    if (out.length > maxOriginalBytes) throw new ImageError("too_large", `re-encoded to ${out.length} bytes`);
    return { bytes: out, format: png ? "png" : "jpeg", width: surface.width, height: surface.height, reencoded: true };
  } finally {
    img.close();
  }
}

/**
 * "Send original": keeps the pixels and quality whenever possible.
 *
 * - JPEG, no orientation: metadata stripped, scan data untouched.
 * - JPEG with an orientation: rotated losslessly when possible; otherwise
 *   re-encoded upright at quality 1.0.
 * - PNG, WebP, GIF: metadata stripped. PNG and WebP with an orientation are
 *   re-encoded upright as PNG, which keeps every pixel (lossy WebP grows,
 *   animated WebP keeps only its first frame; both are rare with EXIF).
 * - HEIC, AVIF and anything else the browser decodes: re-encoded at the
 *   original size as JPEG 0.95, or PNG when transparent.
 */
export async function prepareOriginal(file: Blob, limits: OriginalLimits, backend: ImageBackend = browserBackend): Promise<OriginalImage> {
  const { maxSourceReadBytes, maxOriginalBytes, reencodeJpegQuality } = limits;
  if (maxSourceReadBytes > 0 && file.size > maxSourceReadBytes) {
    throw new ImageError("too_large", `${file.size} bytes`, undefined, "original_too_large");
  }
  const bytes = await readBlob(file);
  const format = sniffFormat(bytes);
  if (format !== "jpeg" && format !== "png" && format !== "webp" && format !== "gif") {
    return reencode(backend, bytes, format, "auto", Math.min(100, Math.max(1, reencodeJpegQuality)) / 100, maxOriginalBytes);
  }
  let stripped: Uint8Array;
  try {
    stripped = stripMetadata(bytes, format);
  } catch {
    // Malformed in a way browsers may tolerate; never pass it through as is.
    return reencode(backend, bytes, format, format === "jpeg" ? "jpeg" : "png", 1, maxOriginalBytes);
  }
  const orientation = format === "gif" ? 1 : readOrientation(bytes);
  if (orientation === 1) {
    if (stripped.length > maxOriginalBytes) {
      throw new ImageError("too_large", `${stripped.length} bytes`, undefined, "original_too_large");
    }
    return { bytes: stripped, format, ...imageSize(stripped, format), reencoded: false };
  }
  if (format === "jpeg") {
    let rotated: Uint8Array | undefined;
    try {
      rotated = rotateJpegLossless(stripped, orientation);
    } catch {
      rotated = undefined;
    }
    if (rotated && rotated.length <= maxOriginalBytes) return { bytes: rotated, format, ...imageSize(rotated, format), reencoded: false };
    return reencode(backend, bytes, format, "jpeg", 1, maxOriginalBytes);
  }
  return reencode(backend, bytes, format, "png", 1, maxOriginalBytes);
}
